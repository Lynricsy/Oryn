/**
 * 线程输入区：发送 / steer / 排队 / 中断按键（`lib/composer.ts`）、`/` 命令菜单、`!`/`!!` bash、文件附件。
 * 是输入坞玻璃托盘里的一节（透明、无边框）：输入框、工具行（附件、模式、模型、发送）、页脚行（模式状态；上下文、成本、速度读数）。
 * `coordinator`（协调对话，M9）：没有模式条；`!` 前缀按普通文本发送；命令菜单与斜杠命令按服务端白名单过滤。
 * 协调对话里全局助手对话（M13）与 Space 协调对话（M52）有附件：文件传进助手文件库，以 `orynFiles` 携带。
 * 线程的项目已绑定 GitHub 时（M14），键入 `#` 弹出该仓库的 issue / PR 候选（`RefMenu`），选中即换成 `issue://owner/repo/N` / `pr://owner/repo/N`
 * 留在输入框里（`RefHighlight` 画底色）；
 * `/` 命令菜单打开时（整段以 `/` 开头）与全局助手对话里不启用；Space 协调对话（`space`）取 Space 所属项目的仓库。
 * omp 推来下一条消息预测时（`composerPrediction`，规则见 `lib/composer-prediction.ts`）在草稿后叠一层灰色幽灵字：
 * Tab / → 或点一下插入（从不发送），有多个候选时插入后再按 Tab 轮换。
 * 常用语与习惯（M47，合并规则见 `lib/composer-suggestions.ts`）：Core 没有灰字时，草稿非空时从常用语与习惯里做本地前缀
 * 补全（空草稿不用习惯补位）；空输入框上方是候选小条（`SuggestionStrip`），点一下填入不发送。展示过的候选（含习惯时）
 * 登记 `shown`（同一组不重复登记），Tab / → / 点击接受时回报 `feedback`；回合结束时本线程的候选失效（习惯随消息增量学习）。
 * 输入命令参数时（`/btw `），光标后同一层灰字给出参数提示（`inlineArgHint`，同 omp TUI），只是提示，不可插入。
 * 占位（折叠的长粘贴、密钥、附件、提及，`useComposerTokens`）：输入框里是字形 + 标签，`TokenHighlight` 画药丸底色，
 * 发送时展开（`lib/composer-tokens.ts`）；粘贴里的密钥先问怎么保护，附件菜单 / `/secret` / 选中文字后 Ctrl/Cmd+Shift+K
 * 主动插入密钥。占位表随草稿保存，发送失败时一并放回。键入 `@` 弹出提及调色板（`useMentionMenu`），选中即插入提及占位。
 * 跨设备同步（`state/composer-sync.ts`）：正文、占位表与已上传的附件随草稿同步；消息帧带上 `orynDraft` 认领发出的那一版，
 * 同一版在另一台设备已发出时不再发送、草稿清空；别的设备的不同草稿显示在输入框上方（`ComposerConflicts`），由主人放置。
 */

import { useQueryClient } from "@tanstack/react-query";
import {
	memo,
	type ReactNode,
	useCallback,
	useEffect,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import type { Schemas } from "../../api/client";
import {
	composerKeys,
	markComposerShown,
	postComposerFeedback,
	useComposerSettings,
	useComposerSuggestions,
} from "../../api/composer-queries";
import { chatModels, fetchModelCatalog } from "../../api/model-catalog-queries";
import { useModelGate } from "../../api/setup-needs";
import { isConnectionError } from "../../lib/action-error";
import { selectionPrompt } from "../../lib/artifacts/prompt";
import { attachmentSendTimeoutMs } from "../../lib/attachments";
import {
	type BusySend,
	composerKeyAction,
	type ParsedInput,
	parseComposerInput,
	setBusySend,
	useBusySend,
	useSendKey,
} from "../../lib/composer";
import {
	composerGhost,
	composerKey,
	coreChoices,
	REPORT_MAX,
	type StripItem,
	shownSet,
	shownSignature,
	stripItems,
} from "../../lib/composer-suggestions";
import {
	EMPTY_TOKENS,
	expandTokens,
	pruneTokens,
	tokensInText,
} from "../../lib/composer-tokens";
import { useImeComposition } from "../../lib/ime";
import { queueLearnFromDemo } from "../../lib/learn-from-demo";
import { selectModel } from "../../lib/model-select";
import {
	SWAP_HOLD_TIMEOUT_MS,
	swapActive,
	threadOrbNow,
} from "../../lib/orb-swap";
import { composeQuoted } from "../../lib/quote";
import { rememberSentTokens } from "../../lib/sent-token-labels";
import { composerShortcuts, formatCombo } from "../../lib/shortcuts";
import {
	carriesAttachments,
	coordinatorAllows,
	matchModelSelector,
	type SlashAction,
} from "../../lib/slash";
import { useCoarsePointer } from "../../lib/viewport";
import { RESTORE_HOLD_TIMEOUT_MS } from "../../lib/workspace-archive";
import type { OmpCommand, SessionState } from "../../omp/types";
import { neverSent, OmpCommandError, realtime } from "../../realtime/socket";
import {
	commandTimeout,
	describeSlashResult,
	dismissViewAwaits,
	isModeCommand,
	isThreadBusy,
	LONG_COMMAND_TIMEOUT_MS,
	promptFrame,
	pushLocalNotice,
	resolveSlashText,
	runModeCommand,
	type SendMode,
	slashPromptFrame,
} from "../../state/actions";
import {
	type ComposerDraft,
	claimComposer,
	composerMounted,
	enqueueComposerRestore,
	getComposerDraft,
	type InFlightDraft,
	isInFlightDraft,
	patchComposerDraft,
	sentStillShown,
	takeComposerFiles,
	useComposerDraft,
	useComposerPendingFiles,
	useSentEdits,
	withoutSent,
} from "../../state/composer-drafts";
import {
	type ComposerClaim,
	claimComposerSend,
	refreshComposer,
	settleComposerSave,
	settleComposerSync,
	unsureImages,
} from "../../state/composer-sync";
import { clearDraftHistory } from "../../state/draft-history";
import { flushDraftSaves, hasUnsavedDrafts } from "../../state/draft-saves";
import {
	hasQueuedMessages,
	stopRun,
	useAutoContinuing,
	useContinuesSoon,
	useStopping,
} from "../../state/stop-run";
import {
	addOptimisticQueue,
	agentQueryable,
	connectionStore,
	getThreadStore,
	isReconnecting,
	releaseOptimisticQueue,
	removeOptimisticQueue,
	settleOptimisticQueue,
	useIndex,
	useThread,
} from "../../state/stores";
import { subagentFiles } from "../../state/subagent-entries";
import type { HeldReason } from "../../state/thread-reducer";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import {
	isReturning,
	returnWaiting,
	useCanReturn,
	useReturning,
} from "../../state/waiting";
import {
	completeCopy,
	getWithheld,
	interruptedMarks,
	newWithholdMark,
	noteDrawing,
	recordDerivation,
	settleWithheld,
	withdrawMarks,
	withheldMarks,
	withheldRefs,
	withholdAttachments,
} from "../../state/withheld";
import { SelectionChip } from "../artifacts/SelectionChip";
import { openPalette } from "../palette/palette-state";
import { NoModelBar } from "../SetupNeeds";
import { ModeStatus, ModeStrip } from "../thread/ModeBar";
import { addRestoredAttachments, splitRestoredDrafts } from "../thread/rewind";
import { useThreadProject } from "../thread/ThreadHeader";
import {
	addPendingPrompt,
	removePendingPrompts,
} from "../transcript/pending-prompt";
import { Icon } from "../ui/icons";
import { describeError, IconButton, Menu, Spinner } from "../ui/primitives";
import { AttachButton, AttachmentStrip } from "./attachments";
import {
	annotateSource,
	attachmentRefs,
	fileContentUrl,
	isSendable,
	missingAttachments,
	newAttachmentKey,
	syncedAttachments,
} from "./attachments-core";
import { CommandMenu, type MenuEntry, useCommandMenu } from "./CommandMenu";
import { ComposerConflicts } from "./ComposerConflicts";
import { ContextReadout, ModelChip, SessionReadout } from "./ComposerMeta";
import {
	ComposerFooter,
	ComposerToolRow,
	composerInputClass,
	INPUT_PAD,
	SendKey,
} from "./ComposerParts";
import { ExpandedEditor } from "./ExpandedEditor";
import { FileDropOverlay, useFileDrop } from "./FileDrop";
import { type AnnotateOrigin, ImageAnnotator } from "./ImageAnnotator";
import { useMentionMenu } from "./MentionMenu";
import { MissingAttachments } from "./MissingAttachments";
import {
	cancelPendingCompaction,
	usePendingCompaction,
} from "./PendingCompaction";
import { RecallNotices } from "./RecallNotices";
import { RefHighlight, RefMenu, useRefMenu } from "./RefMenu";
import { RoleTrack, useRoleActions } from "./RoleTrack";
import {
	ImageHistoryNote,
	RedactedHistoryNotes,
	sameImages,
	untraceable,
} from "./redaction-history";
import { forgetPutBack, putBack } from "./restore-draft";
import { SuggestionStrip } from "./SuggestionStrip";
import { cardTokens, TokenCards } from "./TokenCards";
import { MIRRORED_INPUT, TokenHighlight } from "./TokenHighlight";
import { useComposerTokens } from "./useComposerTokens";
import { useDraftAttachments, useDraftSync } from "./useDraftAttachments";
import { useDraftUndo } from "./useDraftUndo";
import { useExpandedInput, useGrowingInput } from "./useGrowingInput";
import { WaitingBar } from "./WaitingBar";

/** 候选稳定显示这么久才登记一次展示（打字时灰字随草稿变化，不每个字都登记）。 */
const SHOWN_DELAY_MS = 800;
const NO_TEXTS: readonly string[] = [];
/** 发送的先后，见 `putBack`。 */
let sendOrder = 0;

/** 命令确定没有执行：没写出去，或 agent 收到之前就被拒。执行途中才失败、断开的不算，放回去再发会做两遍。 */
function notExecuted(e: unknown): boolean {
	return (
		neverSent(e) ||
		(e instanceof OmpCommandError &&
			[
				"orb_unavailable",
				"agent_unavailable",
				"queue_full",
				"forbidden",
				"invalid_frame",
			].includes(e.code))
	);
}

/** 内容已经在别处，不放回草稿、清空输入区：另一台设备发出了这一版，或没能送达、服务端已把它放在输入框上方。 */
function keptElsewhere(e: unknown): boolean {
	return (
		e instanceof OmpCommandError &&
		(e.code === "draft_already_sent" || e.code === "send_returned")
	);
}

const BUSY_LABEL = {
	aside: "composer.aside",
	steer: "composer.steer",
	follow_up: "composer.queue",
} as const satisfies Record<BusySend, string>;

const BUSY_PLACEHOLDER = {
	aside: "composer.placeholderAside",
	steer: "composer.placeholderBusy",
	follow_up: "composer.placeholderQueue",
} as const satisfies Record<BusySend, string>;

/**
 * 协调对话里按普通文本发送的前缀：没有工作区 / Python 内核，`!`、`$` 不起作用；旁路提问（`?`）只有 Space 的协调对话（`space`）能用。
 */
function coordinatorPlainText(
	kind: ParsedInput["kind"],
	space: boolean,
): boolean {
	return kind === "bash" || kind === "eval" || (kind === "btw" && !space);
}

/** memo：线程页因页头、面板、侧栏开合重渲染时输入区不跟着重算（props 是原始值，`space` 是查询缓存里的同一个对象）。 */
export const Composer = memo(function Composer({
	threadId,
	disabled,
	coordinator = false,
	space,
	dropHandledByParent = false,
	mainline = false,
}: {
	threadId: string;
	disabled?: boolean;
	coordinator?: boolean;
	/** Space 协调对话所属的 Space：协调线程自己没有 `projectId`，项目记在 Space 上 */
	space?: Schemas["Space"];
	/** Bot 主线：模型与思考档位在页头的 Bot 菜单里，输入坞不放模型胶囊与页脚读数 */
	mainline?: boolean;
	/** 外层容器（如线程页整张对话纸面）已接管文件拖拽投放与遮罩时为真，避免双层遮罩与重复加入。 */
	dropHandledByParent?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const busy = useThread(threadId, isThreadBusy);
	/** agent 正在提问：直接打字就是回答（插话会结束提问，见 docs/protocol.md） */
	const asking = useThread(threadId, (s) =>
		s.pendingUi.some((r) => r.method === "form"),
	);
	const stopping = useStopping(threadId);
	// 目标或循环的两轮之间：没有回合在跑，但下一轮马上自动开始，停止照样可用
	const continuesSoon = useContinuesSoon(threadId) && !busy;
	const stoppable = useAutoContinuing(threadId) || busy;
	// 没有回合在跑、也没有自动续跑，但有消息排着没送出：停止就是取回它们
	const canReturn = useCanReturn(threadId);
	const returning = useReturning(threadId);
	const commands = useThread(threadId, (s) => s.commands);
	const preciseSupported = useThread(
		threadId,
		(s) => typeof s.state?.preciseModeEnabled === "boolean",
	);
	const editorText = useThread(threadId, (s) => s.editorText);
	const prediction = useThread(threadId, (s) => s.composerPrediction);
	// 草稿与错误行存在组件外（按线程）：跨 compact 断点、切线程重新挂载时不丢
	const text = useComposerDraft(threadId, (d) => d.text);
	const tokens = useComposerDraft(threadId, (d) => d.tokens);
	const error = useComposerDraft(threadId, (d) => d.error);
	const quote = useComposerDraft(threadId, (d) => d.quote);
	const insert = useComposerDraft(threadId, (d) => d.insert);
	const inFlight = useComposerDraft(threadId, (d) => d.inFlight);
	/** 程序改写正文：不经过编辑事件，等待中的那一段从此不再认。 */
	const rewrite = (patch: Partial<ComposerDraft>) =>
		patchComposerDraft(threadId, patch, true);
	const setText = (next: string) => rewrite({ text: next });
	const setError = (next: unknown) =>
		patchComposerDraft(threadId, { error: next });
	// 连接恢复后，「没有连上」的红字随之去掉
	useEffect(() => {
		const clear = () => {
			if (isConnectionError(getComposerDraft(threadId).error))
				patchComposerDraft(threadId, { error: null });
		};
		// 离开这条线程期间恢复的
		if (connectionStore.getState().status === "open") clear();
		return connectionStore.subscribe((now, before) => {
			if (now.status === "open" && before.status !== "open") clear();
		});
	}, [threadId]);
	const clearQuote = () => patchComposerDraft(threadId, { quote: null });
	const artifactSelection = useComposerDraft(
		threadId,
		(d) => d.artifactSelection,
	);
	const clearSelection = () =>
		patchComposerDraft(threadId, { artifactSelection: null });
	const [bashRunning, setBashRunning] = useState(false);
	const [active, setActive] = useState(0);
	const [menuDismissed, setMenuDismissed] = useState(false);
	/** 上一条斜杠命令没有带走附件（附件留在输入区）时，那条命令的名字。 */
	const [keptFor, setKeptFor] = useState<string | null>(null);
	/** 上一条消息没有带走的附件（条目 key） */
	const [left, setLeft] = useState<readonly string[]>([]);
	/** 因为有附件没加上而停下的那次发送 */
	const [blocked, setBlocked] = useState<SendMode | null>(null);
	const escAt = useRef<number | null>(null);
	const sendKey = useSendKey();
	const coarse = useCoarsePointer();
	const ref = useRef<HTMLTextAreaElement>(null);
	const rootRef = useRef<HTMLDivElement>(null);
	/** 正在标注的附件（T28）：`src` 是本机选的原始文件，没有时是它的地址。 */
	const [annotating, setAnnotating] = useState<{
		key: string;
		name: string;
		src: string | File;
		origin: AnnotateOrigin;
		/** 副本没被采用，原图已从草稿移除 */
		refused?: boolean;
		/** 打开时原图的条目 key 与附件 id：标注途中草稿可能换成别的设备的版本，条目随之不在了 */
		refs: readonly string[];
		/** 底图是同一张图已打码的那份，不是主人点的这一份 */
		base: boolean;
		/** 这个浏览器以前在这张图上没画完的打码：画完这次就由它接替 */
		interrupted: readonly string[];
		/** 打开时已有的「无法确认来源」的图片，完成后只提示新出现的 */
		unsure: ReadonlyMap<string, string>;
	} | null>(null);
	/** 这次标注眼下的打码在原图上加的不可发送标记；没有打码（或撤销了）时为空。 */
	const redactMark = useRef<string | null>(null);
	/** 与正在打码的图内容相同的别的条目的 key 与附件 id：一起登记为不可发送。 */
	const twinRefs = useRef<readonly string[]>([]);
	/** 这次标注的副本的条目 key：登记过来源、还没放进草稿时，重试沿用它。 */
	const annotateSession = useRef(0);
	const copyKey = useRef<{ key: string; redacted: boolean } | null>(null);
	useRoleActions(threadId, !disabled);
	const kind = useIndex((s) => s.threads[threadId]?.kind);
	const assistant = kind === "assistant";
	// 全局助手、Bot 与 Space 的协调对话走助手文件库（`orynFiles`）；工作线程走附件（`orynAttachments`）
	const library = assistant || kind === "space";
	const inSpace = space !== undefined || kind === "space";
	const canAttach = !coordinator || library;
	const att = useDraftAttachments(threadId, {
		threadId,
		library,
		// 新加入的附件在光标处插入附件占位（`tok` 在下面创建，回调只在事件里调用）
		onAdd: (added) => tok.insertAttachments(added),
	});
	/** 发送命令的应答时限：带线程附件时覆盖服务端的就绪等待与投递上限（attachmentSendTimeoutMs），否则用 base。 */
	const sendTimeout = (base?: number) =>
		att.attachmentIds.length > 0
			? Math.max(base ?? 0, attachmentSendTimeoutMs(att.attachmentBytes))
			: base;
	const fileDrop = useFileDrop({
		enabled: canAttach && !disabled && !dropHandledByParent,
		onFiles: (files) => void att.addFiles(files),
	});
	// 右键菜单「引用到输入框」送来的图片：挂上后加入附件列表
	const pendingFiles = useComposerPendingFiles(threadId);
	const addFiles = att.addFiles;
	useEffect(() => {
		if (pendingFiles.length === 0) return;
		const files = takeComposerFiles(threadId);
		if (canAttach) void addFiles(files);
	}, [pendingFiles, threadId, canAttach, addFiles]);
	const menu = useCommandMenu(
		threadId,
		text,
		commands,
		coordinator ? (inSpace ? "space" : "coordinator") : "thread",
		preciseSupported,
	);
	const menuOpen = menu !== null && !menuDismissed;
	const entries = menu?.entries ?? [];
	const threadProjectId = useIndex((s) => s.threads[threadId]?.projectId);
	const projectId = space?.projectId ?? threadProjectId;
	const linkedRepos = useIndex((s) => s.threads[threadId]?.linkedRepos);
	const project = useThreadProject(projectId);
	const [caret, setCaret] = useState(0);
	/** 放大编辑层（T54）开着：输入块挂进全屏面板，输入坞里不再放它。 */
	const [expanded, toggleExpanded] = useExpandedInput(ref, setCaret);
	const tok = useComposerTokens({
		get: () => {
			const d = getComposerDraft(threadId);
			return { text: d.text, tokens: d.tokens };
		},
		set: (next) =>
			patchComposerDraft(threadId, { text: next.text, tokens: next.tokens }),
		inputRef: ref,
		expanded,
		onCaret: setCaret,
		threadId,
		projectId,
		addFiles: canAttach ? (files) => void att.addFiles(files) : undefined,
		removeAttachments: (keys) => {
			for (const k of keys) discardAttachment(k);
		},
	});
	useDraftUndo(threadId, ref, {
		restore: att.restore,
		remove: (key) => discardAttachment(key),
		onCaret: setCaret,
	});
	const missing = useMemo(
		() => missingAttachments(att.items, text, tokens),
		[att.items, text, tokens],
	);
	// 附件条上的粘贴 / 密钥卡片：输入框里出现的占位
	const cards = useMemo(
		() => cardTokens(tokensInText(text, tokens)),
		[text, tokens],
	);
	const refsOn = (!coordinator || space !== undefined) && !text.startsWith("/");
	// 前缀在协调对话里不起作用时输入中就写明，不悄悄按普通文本发出
	const prefixAsText =
		coordinator && coordinatorPlainText(parseComposerInput(text).kind, inSpace);
	const refMenu = useRefMenu({
		projectId: refsOn && project?.github?.bound ? project.id : undefined,
		// 关联仓库（M53）：克隆就绪的那些也取候选
		linkedProjectIds: refsOn
			? linkedRepos?.filter((r) => r.state === "ready").map((r) => r.projectId)
			: undefined,
		text,
		caret,
		tokens,
		repo: project?.github?.fullName,
		insertToken: tok.insertToken,
	});
	// `@` 提及调色板：选中候选插入提及占位；「新建密钥…」打开掩码输入对话框（输入 `/` 命令时不启用）
	const mention = useMentionMenu({
		threadId,
		projectId,
		text,
		caret,
		insertToken: tok.insertToken,
		replaceRange: tok.replaceRange,
		onCreateSecret: (name) => tok.openSecretDialog(name ? { name } : undefined),
		enabled: !disabled && !text.startsWith("/"),
		space: kind === "space",
	});
	const ime = useImeComposition();
	/** 最近一次从预测插入的文本（轮换用）；之后的任何其他编辑都清掉它。 */
	const [inserted, setInserted] = useState<string | null>(null);
	const ghostRef = useRef<HTMLDivElement>(null);
	const ghostHintId = useId();
	// 常用语与习惯（M47）：「显示常用语」「学习」关着时服务端给空列表
	const qc = useQueryClient();
	const modelGate = useModelGate();
	const suggestions = useComposerSuggestions(threadId, !disabled).data;
	const learning = useComposerSettings().data?.learning ?? true;
	const phrases = suggestions?.phrases ?? NO_TEXTS;
	const habits = useMemo(
		() => suggestions?.habits.map((h) => h.text) ?? NO_TEXTS,
		[suggestions],
	);
	const predicted = composerGhost({
		core: prediction,
		phrases,
		habits,
		draft: text,
		caret,
		// 菜单、输入法组字、发送途中都不显示；Core 灰字另要求 agent 空闲
		enabled:
			!disabled &&
			!inFlight &&
			!ime.composing &&
			!menuOpen &&
			!refMenu.open &&
			!mention.open,
		coreEnabled: !busy,
		inserted,
	});
	const ghost = predicted.ghost;
	/** 空输入框上方的小条：跟 Core 候选与当前灰字去重。 */
	const strip =
		text === "" && !disabled && !inFlight
			? stripItems({
					phrases,
					habits,
					exclude: [
						...coreChoices(prediction),
						...(ghost ? [ghost.choice] : []),
					],
				})
			: [];
	const shown = shownSet(ghost?.choice ?? null, strip);
	const shownRef = useRef(shown);
	shownRef.current = shown;
	const shownSig = shownSignature(shown);
	/** 上一次登记过的展示（签名）：同一组不重复登记；接受后清掉，之后再展示同一组照常登记。 */
	const lastShown = useRef("");
	// 只有习惯会被计数：展示里有习惯、这个线程学习时才登记
	const reportable = suggestions?.scope !== undefined && learning;
	const habitKeys = useMemo(() => new Set(habits.map(composerKey)), [habits]);
	const showsHabit = shown.some((s) => habitKeys.has(composerKey(s)));
	useEffect(() => {
		if (!reportable || !showsHabit || shownSig === lastShown.current) return;
		const timer = setTimeout(() => {
			lastShown.current = shownSig;
			markComposerShown(threadId, shownRef.current);
		}, SHOWN_DELAY_MS);
		return () => clearTimeout(timer);
	}, [reportable, showsHabit, shownSig, threadId]);
	/** 主人接受了一个候选（Tab / → / 点击）：回报这一次展示。 */
	const reportAccepted = (accepted: string) => {
		if (!reportable) return;
		postComposerFeedback(
			threadId,
			accepted.slice(0, REPORT_MAX),
			shownRef.current,
		);
		lastShown.current = "";
	};
	// 回合结束：这轮的消息已学进习惯，重拉本线程的候选
	const wasBusy = useRef(busy);
	useEffect(() => {
		if (wasBusy.current && !busy)
			void qc.invalidateQueries({
				queryKey: composerKeys.suggestions(threadId),
			});
		wasBusy.current = busy;
	}, [busy, qc, threadId]);
	/** 命令参数灰字：单行、光标在末尾、非输入法组字时显示在草稿后；不可点、不随 Tab 插入。预测灰字优先。 */
	const argHint =
		!ghost &&
		!disabled &&
		!ime.composing &&
		caret >= text.length &&
		!text.includes("\n")
			? menu?.inlineHint
			: undefined;

	/** 接受预测：草稿换成完整候选、光标放到末尾；从不发送。 */
	const acceptPrediction = (choice: string) => {
		// 同步提交新草稿，再同步放光标：同一次按键里 React 的 onSelect 读到的已是新值的末尾，
		// 不会把 caret 改回旧位置（否则轮换序号与下一次 Tab 会失效）
		flushSync(() => {
			setText(choice);
			setInserted(choice);
			setCaret(choice.length);
			setMenuDismissed(false);
		});
		const el = ref.current;
		if (!el) return;
		el.focus({ preventScroll: true });
		el.setSelectionRange(choice.length, choice.length);
	};

	/** 点小条：草稿换成这条候选、光标放到末尾；从不发送，不进入 Core 的轮换。 */
	const pickSuggestion = (item: StripItem) => {
		reportAccepted(item.text);
		flushSync(() => {
			setText(item.text);
			setInserted(null);
			setCaret(item.text.length);
			setMenuDismissed(false);
		});
		const el = ref.current;
		if (!el) return;
		el.focus({ preventScroll: true });
		el.setSelectionRange(item.text.length, item.text.length);
	};

	// omp 的 set_editor_text / 会话树跳转带回的草稿；同一份只并入一次（重新挂载时 store 里仍是它）
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只由新的 editorText 触发
	useEffect(() => {
		if (!editorText || getComposerDraft(threadId).editorText === editorText)
			return;
		const prev = getComposerDraft(threadId).text;
		rewrite({
			editorText,
			text: editorText.prepend ? `${editorText.text}${prev}` : editorText.text,
		});
		ref.current?.focus();
	}, [editorText]);
	useDraftSync(threadId, att.applyRestore);

	// 新的引用回复：光标放到回复处（正文末尾）。重新挂载时 store 里仍是同一份引用，不重复抢焦点
	const quoteSeen = useRef(quote);
	useEffect(() => {
		if (!quote || quote === quoteSeen.current) return;
		quoteSeen.current = quote;
		const el = ref.current;
		if (!el) return;
		el.focus({ preventScroll: true });
		el.setSelectionRange(el.value.length, el.value.length);
	}, [quote]);

	// 「引用到输入框」：接到正文末尾（与原文空一行），光标放到最后。挂载时就带着 insert（分享进来先选落点再跳到线程页）
	// 会被 StrictMode 或同一线程的另一个输入区重复执行：只认 store 里还没被取走的那一份
	useEffect(() => {
		if (!insert) return;
		const draft = getComposerDraft(threadId);
		if (draft.insert !== insert) return;
		const prev = draft.text;
		const next = prev.trim()
			? `${prev.replace(/\s+$/, "")}\n\n${insert.text}`
			: insert.text;
		patchComposerDraft(threadId, { text: next, insert: null });
		requestAnimationFrame(() => {
			const el = ref.current;
			if (!el) return;
			el.focus({ preventScroll: true });
			el.setSelectionRange(el.value.length, el.value.length);
		});
	}, [insert, threadId]);

	// 重新挂载后尽力恢复卸载时的光标与焦点；卸载时（DOM 还在）记下它们
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		const sel = getComposerDraft(threadId).selection;
		if (sel) {
			const idle =
				document.activeElement === null ||
				document.activeElement === document.body;
			if (sel.focused && idle) el.focus();
			el.setSelectionRange(sel.start, sel.end);
		}
		return () => {
			patchComposerDraft(threadId, {
				selection: {
					start: el.selectionStart,
					end: el.selectionEnd,
					focused: document.activeElement === el,
				},
			});
		};
	}, [threadId]);

	useGrowingInput(ref, text, expanded, {
		ref: ghostRef,
		text: ghost?.suffix ?? argHint ?? "",
	});

	// biome-ignore lint/correctness/useExhaustiveDependencies: 候选数变化时重置高亮项
	useEffect(() => {
		setActive(0);
	}, [entries.length]);

	// 提交时的草稿快照：应答回来时只有草稿仍是那一份才清空（等待期间的新输入保留）。
	// 文字以草稿 store 为准：应答可能在输入区重新挂载之后才到
	const draftRef = useRef({
		text,
		tokens,
		items: att.items,
		quote,
		artifactSelection,
	});
	draftRef.current = {
		text,
		tokens,
		items: att.items,
		quote,
		artifactSelection,
	};
	// 异步命令应答落地时用户可能已切到别的线程（切线程会卸载本输入区）：对话框是全局单值、由当前页面消费，
	// 旧线程的应答不得在新线程打开 / 覆盖对话框。按线程登记而非按实例：跨断点重新挂载仍算留在本线程
	useEffect(() => claimComposer(threadId), [threadId]);

	/**
	 * 发出的正文：用户原文后接选中的元素（`selectionPrompt`），引用回复的引用块放在最前。
	 * 原文为空（只发附件）时不留开头的空行。
	 */
	const outgoing = (body: string, sent: typeof draftRef.current) => {
		const sel = sent.artifactSelection;
		const withSel = sel
			? body
				? selectionPrompt(body, sel, t)
				: selectionPrompt("", sel, t).trimStart()
			: body;
		return sent.quote ? composeQuoted(sent.quote.text, withSel) : withSel;
	};

	/** 摘走随消息发出的附件；有留下的就说明是哪几张。 */
	const detachSent = (sent: typeof draftRef.current) => {
		att.clearSent(sent.items);
		setLeft(sent.items.filter((i) => !isSendable(i)).map((i) => i.key));
	};

	/**
	 * 清空输入区，`sent` 是发出的那份草稿：没有随消息发出的附件留着；`withRefs` 时一并清掉随它发出的引用与选中的元素——
	 * 等待期间换了一段引用或另选了元素的，新的留着。
	 */
	const reset = (
		sent: typeof draftRef.current,
		withRefs = true,
		rest = { text: "", tokens: EMPTY_TOKENS },
	) => {
		patchComposerDraft(threadId, rest);
		clearDraftHistory(threadId);
		detachSent(sent);
		setMenuDismissed(false);
		if (!withRefs) return;
		const now = getComposerDraft(threadId);
		patchComposerDraft(threadId, {
			quote: now.quote === sent.quote ? null : now.quote,
			artifactSelection:
				now.artifactSelection === sent.artifactSelection
					? null
					: now.artifactSelection,
		});
	};

	/**
	 * 应答成功后：草稿仍是发出的那份才清空；改过的留着，但随消息发出的附件一律摘出草稿（不删除：
	 * 历史消息仍引用它们，留在草稿里会被下一条重复带上，或经 × 永久删除）。
	 */
	const resetIfUnchanged = (
		sent: typeof draftRef.current,
		withRefs: boolean,
	) => {
		const now = getComposerDraft(threadId);
		const same = now.text === sent.text && !now.inFlight?.edited;
		if (same && draftRef.current.items === sent.items) reset(sent, withRefs);
		else {
			clearTextIfUnchanged(sent);
			detachSent(sent);
			tok.dropAttachmentTokens(sent.items.filter(isSendable).map((i) => i.key));
		}
	};

	// 组字途中改输入框的值会打断输入法：这些改动等组字结束（或失焦、卸载）再做，次序不变
	const deferred = useRef<(() => void)[]>([]);
	const runDeferred = useCallback(() => {
		for (const f of deferred.current.splice(0)) f();
	}, []);
	const stopComposing = ime.onBlur;
	useEffect(
		() => () => {
			stopComposing(); // 之后才到的应答直接做，不再排队
			runDeferred();
		},
		[runDeferred, stopComposing],
	);
	useSentEdits(ref, () => getComposerDraft(threadId).inFlight);
	const afterIme = (f: () => void) => {
		if (ime.isComposing() || deferred.current.length > 0)
			deferred.current.push(f);
		else f();
	};

	/** 消息已发出：只去掉它那一段，等待期间新写的、新加的附件与引用留着；认不出那一段时全部留下并说明。 */
	const takeSent = (sent: typeof draftRef.current, marker: InFlightDraft) =>
		afterIme(() => {
			const now = getComposerDraft(threadId);
			const mine = now.inFlight === marker;
			const { edited } = marker; // 下面自己去掉那一段也是一次改动
			const text = mine ? withoutSent(marker, now.text) : now.text;
			const clear = () =>
				reset(sent, true, { text, tokens: pruneTokens(text, now.tokens) });
			const el = ref.current;
			if (text && el && text !== now.text) {
				const caret = text.length - now.text.length + el.selectionStart;
				flushSync(clear);
				el.setSelectionRange(Math.max(0, caret), Math.max(0, caret));
			} else clear();
			tok.dropAttachmentTokens(sent.items.filter(isSendable).map((i) => i.key));
			if (!mine) return;
			patchComposerDraft(threadId, { inFlight: null });
			if (edited) showToast({ text: t("composer.sentStillHere") });
		});

	/** 在途命令带着的附件可能已交付：移除只摘出草稿、不删除上传。 */
	const discardAttachment = (key: string) => {
		if (getComposerDraft(threadId).inFlight?.keys.includes(key))
			att.detach([key]);
		else att.remove(key);
	};

	/** 附件条上的 ×：移除附件，连同输入框里它的占位。 */
	const removeAttachment = (key: string) => {
		if (error) setError(null);
		tok.dropAttachmentTokens([key]);
		discardAttachment(key);
	};

	/** 打码途中移除原图：不能随撤销回来。 */
	const removeOriginal = (key: string) => {
		removeAttachment(key);
		clearDraftHistory(threadId);
	};

	/**
	 * 附件条上的「标注」：打开标注对话框（原图已上传与否决定对话框里的说明）。这张图已有一份包含全部打码的副本时，默认在那份上
	 * 继续：从原图或别的分支重新打码会漏掉已经遮过的地方，画完还要主人确认。`original`：主人要用点的这一份。
	 */
	const openAnnotator = (key: string, original = false) => {
		const item = att.items.find((i) => i.key === key);
		const source = item && annotateSource(item);
		if (!item || !source) return;
		const src = source.file ?? source.src;
		if (!src) return;
		const copy = original ? undefined : completeCopy(threadId, item);
		const base = copy?.ref ? fileContentUrl(copy.ref) : src;
		setAnnotating({
			key,
			name: item.name,
			src: base,
			origin: source.uploaded ? "uploaded" : "local",
			refs: copy?.ref ? [copy.ref] : withheldRefs(item),
			base: !!copy?.ref,
			interrupted: interruptedMarks(threadId, item),
			unsure: unsureImages(threadId),
		});
		redactMark.current = null;
		copyKey.current = null;
		twinRefs.current = [];
		// 比对内容要读文件：读完时已经画了打码的，这时补登记
		const session = ++annotateSession.current;
		void findTwins(key, base).then((twins) => {
			if (annotateSession.current === session && redactMark.current && twins)
				withholdAttachments(threadId, twins, [redactMark.current]);
		});
	};

	/** 找出与底图内容相同的别的条目；没有时返回空。 */
	const findTwins = async (
		key: string,
		src: string | Blob,
	): Promise<readonly string[] | null> => {
		const twins = await sameImages(draftRef.current.items, key, src).catch(
			() => [],
		);
		twinRefs.current = twins.flatMap(withheldRefs);
		return twins.length > 0 ? twinRefs.current : null;
	};

	/** 底图的条目 key 与附件 id，连同内容相同的别的条目。 */
	const annotatedRefs = (): readonly string[] => [
		...new Set([...sourceRefs(), ...twinRefs.current]),
	];
	const sourceRefs = (): readonly string[] => {
		if (annotating?.base) return annotating.refs;
		const item = draftRef.current.items.find((i) => i.key === annotating?.key);
		return item ? withheldRefs(item) : (annotating?.refs ?? []);
	};

	/**
	 * 标注层里有打码时，原图立即登记为不可发送（同一张图的其他未打码版本由服务端一并登记）：切线程、关页面、别的设备接手都不会
	 * 把它发出去。撤销打码从全部版本上撤回这次加的标记，别处加的不动；撤销过的标记不能再用，重画时换一个。
	 */
	const onRedactedChange = (redacted: boolean) => {
		const refs = annotatedRefs();
		const mark = redactMark.current;
		if (refs.length === 0 || redacted === (mark !== null)) return;
		if (mark === null) {
			redactMark.current = newWithholdMark();
			noteDrawing(redactMark.current, true);
			withholdAttachments(threadId, refs, [redactMark.current]);
		} else {
			withdrawRedaction();
		}
	};

	/** 这次打码没有完成：作废它的标记。没存上时图片仍不可发送，主人可以在附件条上放弃它。 */
	const withdrawRedaction = () => {
		const marks = redactMark.current ? [redactMark.current] : [];
		if (copyKey.current?.redacted) marks.push(`copy:${copyKey.current.key}`);
		redactMark.current = null;
		copyKey.current = null;
		void withdrawMarks(threadId, annotatedRefs(), marks).then(
			() => {
				for (const m of marks) noteDrawing(m, false);
			},
			() => undefined,
		);
	};

	const closeAnnotator = () => {
		setAnnotating(null);
	};

	/**
	 * 标注完成：副本替换原附件（原图摘出草稿、删除上传，不随消息发送），输入框里指向原图的占位改指副本；
	 * 草稿里不再留任何引用原图的占位或附件 id。替换成功才关掉标注层；没替换（副本超限、原附件已不在）时返回原因，
	 * 标注层保留编辑供重试，原图不再可发送。
	 * 副本的来源在服务端存好之前副本不进草稿：没存上时抛出，标注层显示原因，可以再点「完成」。
	 * 放进草稿之前先与服务端对齐：别的设备改过草稿时输入框换成那一版，原图可能已不在里面，这时副本加在末尾并说明；
	 * 那一版里没打码的图由来源关系标为不可发送。
	 */
	const finishAnnotation = async (
		file: File,
		redacted: boolean,
	): Promise<string | undefined> => {
		const cur = annotating;
		if (!cur) return;
		// 上一次「完成」登记了来源但没放进草稿（应答丢了、副本超限）：重试时还是同一份副本，不另算一次打码
		if (copyKey.current?.redacted !== redacted) {
			copyKey.current = { key: newAttachmentKey(), redacted };
			if (redacted) await findTwins(cur.key, cur.src);
		}
		const { key } = copyKey.current;
		const twins = redacted ? twinRefs.current : [];
		const marks = [
			...cur.interrupted,
			...(redactMark.current ? [redactMark.current] : []),
		];
		await recordDerivation(
			threadId,
			{ key, name: file.name },
			{
				refs: redacted ? annotatedRefs() : sourceRefs(),
				redacted,
				marks,
			},
		);
		if (redacted) for (const m of marks) noteDrawing(m, false);
		await settleComposerSync(threadId);
		// 对齐时换上的附件由 effect 放进附件条，先让它落地
		flushSync(() => undefined);
		const inFlight =
			getComposerDraft(threadId).inFlight?.keys.includes(cur.key) === true;
		const source = draftRef.current.items.find((i) => i.key === cur.key);
		const { refused, appended } = att.replace(cur.key, key, file, {
			keepUpload: inFlight,
			untraced: source && untraceable(source),
		});
		if (refused !== undefined) {
			setAnnotating({ ...cur, refused: true });
			return refused;
		}
		redactMark.current = null;
		copyKey.current = null;
		closeAnnotator();
		// 另一台设备也打过码：这份缺它遮的地方，或原图上还有没画完的打码
		const held = withheldMarks(getWithheld(threadId), { key }).length > 0;
		if (redacted && held)
			showToast({ text: t("imageAnnotator.partial", { name: file.name }) });
		else if (appended)
			showToast({
				text: t(
					redacted
						? "imageAnnotator.appendedRedacted"
						: "imageAnnotator.appended",
				),
			});
		const names = draftRef.current.items
			.filter((i) => twins.includes(i.key))
			.map((i) => i.name);
		if (names.length > 0)
			showToast({
				text: t("imageAnnotator.twins", {
					names: names.join(t("attachments.nameSep")),
				}),
			});
		const unsure = [...unsureImages(threadId)].filter(
			([k]) => !cur.unsure.has(k),
		);
		if (unsure.length > 0)
			showToast({
				text: t("attachments.unsureNotice", {
					names: unsure.map(([, name]) => name).join(t("attachments.nameSep")),
				}),
			});
		const { tokens: table } = getComposerDraft(threadId);
		patchComposerDraft(threadId, {
			tokens: table.map((x) =>
				(x.kind === "image" || x.kind === "file") && x.key === cur.key
					? { ...x, key }
					: x,
			),
		});
		// 原图不能随撤销回来
		clearDraftHistory(threadId);
	};

	/**
	 * 发送失败：把发出的那份草稿放回输入区（见 `putBack`），引用、选中的元素、附件空着才放回。
	 * 附件经线程级恢复队列交还：回执可能在本输入区卸载（切线程、跨断点）后才到，由下一次挂上的输入区接管。
	 */
	const restoreDraft = (sent: typeof draftRef.current, order: number) => {
		setLeft([]);
		const now = getComposerDraft(threadId);
		rewrite({
			...putBack(threadId, now, sent, order),
			quote: now.quote ?? sent.quote,
			artifactSelection: now.artifactSelection ?? sent.artifactSelection,
		});
		if (sent.items.length > 0)
			enqueueComposerRestore(threadId, {
				kind: "unsent",
				items: sent.items.map((i) => ({ ...i, tried: true })),
			});
	};

	/** 命令没有带走附件：只清掉命令文本，附件和后写的留在输入区。 */
	const clearTextIfUnchanged = (sent: typeof draftRef.current) =>
		afterIme(() => {
			clearDraftHistory(threadId);
			const { text, tokens, inFlight: mine } = getComposerDraft(threadId);
			const rest = mine?.body === sent.text ? withoutSent(mine, text) : text;
			if (rest === text) return;
			patchComposerDraft(threadId, {
				text: rest,
				tokens: pruneTokens(rest, tokens),
			});
			clearDraftHistory(threadId);
			setMenuDismissed(false);
		});

	/** `!` 与 `$`：不带附件，执行前就清掉命令文本；没有执行到的放回来。 */
	const runCommand = async (
		sent: typeof draftRef.current,
		order: number,
		frame: OmpCommand,
	) => {
		clearTextIfUnchanged(sent);
		if (sent.items.length > 0)
			setKeptFor(sent.text.trim().split(/\s/)[0] ?? "");
		setBashRunning(true);
		try {
			await realtime.cmd(threadId, frame, 3_600_000);
		} catch (e) {
			if (notExecuted(e)) {
				setKeptFor(null);
				afterIme(() => restoreDraft(sent, order));
			}
			throw e;
		} finally {
			setBashRunning(false);
		}
	};

	const notifyResult = (frame: OmpCommand, data: unknown) => {
		const r = describeSlashResult(frame, data);
		if (r)
			pushLocalNotice(
				threadId,
				r.level,
				t(r.key, {
					...r.params,
					why: r.whyKey ? t(r.whyKey) : undefined,
				}),
			);
	};

	const runSlash = async (
		action: SlashAction,
		mode: SendMode,
		name: string,
	) => {
		if (coordinator && !coordinatorAllows(action, inSpace))
			throw new Error(t("composer.coordinatorUnavailable", { name }));
		const ui = uiStore.getState();
		switch (action.kind) {
			case "rpc": {
				const data = isModeCommand(action.frame)
					? await runModeCommand(threadId, action.frame)
					: await realtime.cmd(
							threadId,
							action.frame,
							commandTimeout(action.frame),
						);
				notifyResult(action.frame, data);
				return;
			}
			case "mode_prompt":
				// 与 TUI 一致：先进入模式，再把 prompt（连同附件）作为该模式的第一条消息发出
				if (action.frame) await runModeCommand(threadId, action.frame);
				// 斜杠命令发出的也是主人的消息：挂起的视图调用先以「改用文字回复」结束（C5）
				dismissViewAwaits(threadId);
				if (hasUnsavedDrafts(threadId)) await flushDraftSaves(threadId);
				await realtime.cmd(
					threadId,
					slashPromptFrame(
						mode,
						action.prompt,
						att.contents,
						att.attachmentIds,
						att.fileIds,
					),
					sendTimeout(),
				);
				return;
			case "queue":
				dismissViewAwaits(threadId);
				if (hasUnsavedDrafts(threadId)) await flushDraftSaves(threadId);
				await realtime.cmd(
					threadId,
					promptFrame(
						"follow_up",
						action.message,
						att.contents,
						att.attachmentIds,
						att.fileIds,
					),
					sendTimeout(),
				);
				return;
			case "select_model": {
				// 中央模型目录里的对话模型（不问线程的 agent）；切换命令照旧发给线程
				const models = chatModels(await fetchModelCatalog());
				const model = matchModelSelector(models, action.selector);
				if (!model) {
					if (composerMounted(threadId))
						ui.open({ kind: "model", query: action.selector });
					return;
				}
				await selectModel(threadId, model);
				const state = (await realtime.cmd(threadId, {
					type: "get_state",
				})) as SessionState;
				getThreadStore(threadId)
					.getState()
					.apply([{ type: "state", state }]);
				pushLocalNotice(
					threadId,
					"info",
					t("slash.result.model", { model: model.name || model.id }),
				);
				return;
			}
			case "open_tree":
				ui.open({ kind: "tree" });
				return;
			case "open_rewind":
				ui.open({ kind: "rewind" });
				return;
			case "open_fork":
				ui.open({ kind: "fork" });
				return;
			case "open_model":
				ui.open({ kind: "model" });
				return;
			case "open_goal":
				ui.open({ kind: "goal" });
				return;
			case "open_btw":
				ui.open({ kind: "btw" });
				return;
			case "open_secret":
				tok.openSecretDialog();
				return;
			case "ask_btw":
				// Core 先写入运行中的记录再应答；成功后打开对话框看流式回答（已有运行中的会被拒，错误留在输入区）
				await realtime.cmd(threadId, {
					type: "btw",
					question: action.question,
				});
				if (composerMounted(threadId)) ui.open({ kind: "btw" });
				return;
			case "open_changes":
				ui.openPanel("changes");
				return;
			case "open_subagents": {
				ui.openPanel("info");
				if (ui.collapsedCards.subagents) ui.toggleCard("subagents");
				// 子 agent 卡没有内容时不显示：说明一下，免得看起来没反应
				const s = getThreadStore(threadId).getState();
				if (
					Object.keys(s.subagents).length === 0 &&
					subagentFiles(s.entries).length === 0
				)
					pushLocalNotice(threadId, "info", t("slash.result.noSubagents"));
				return;
			}
			case "review_plan":
				if (!getThreadStore(threadId).getState().planProposal)
					throw new Error(t("slash.noPlan"));
				ui.reviewPlan();
				return;
			case "report":
				ui.open({ kind: "report", report: action.report });
				return;
			case "new_thread":
				if (space)
					ui.seedHome({
						text: "",
						projectId: space.projectId,
						space: { id: space.id, name: space.name, icon: space.icon },
					});
				navigate("/");
				return;
			case "thread_search":
				// 线程搜索在命令面板里（侧栏的搜索入口同样打开它）
				openPalette();
				return;
			case "needs_args":
				throw new Error(
					t("slash.needsArgs", { name: action.name, usage: action.usage }),
				);
			case "bad_args":
				throw new Error(
					t("slash.badArgs", {
						name: action.name,
						arg: action.arg,
						usage: action.usage,
					}),
				);
			case "unavailable":
				throw new Error(
					t(`slash.unavailable.${action.reason}`, { name: action.name }),
				);
			case "prompt":
				dismissViewAwaits(threadId);
				if (hasUnsavedDrafts(threadId)) await flushDraftSaves(threadId);
				await realtime.cmd(
					threadId,
					action.attach
						? slashPromptFrame(
								mode,
								action.text,
								att.contents,
								att.attachmentIds,
								att.fileIds,
							)
						: slashPromptFrame(mode, action.text),
					action.attach
						? sendTimeout(LONG_COMMAND_TIMEOUT_MS)
						: LONG_COMMAND_TIMEOUT_MS,
				);
				return;
		}
	};

	const busySend = useBusySend();
	/** 普通文字；命令、`.` 继续、`->` 排队有自己的执行方式，不按选的方式发 */
	const plainText = ["empty", "text"].includes(parseComposerInput(text).kind);
	/** 这一条能不能旁问：带附件、引用了密钥、是命令、在回答提问时都按引导发（控制面也这样核对）。 */
	const asideFits =
		!coordinator &&
		!asking &&
		!att.hasFiles &&
		!artifactSelection &&
		!text.includes("@s:") &&
		!tokensInText(text, tokens).some((x) => x.kind === "secret") &&
		plainText;
	/** 忙碌时按发送键、点发送钮实际怎样发 */
	const busyMode: BusySend =
		coordinator || asking || !plainText || (busySend === "aside" && !asideFits)
			? "steer"
			: busySend;

	/** 正在等不可发送记录存好、随后就要发送的那次提交。 */
	const recording = useRef(false);
	/** 这次提交刚重新核对过模型清单，不再核对。 */
	const modelChecked = useRef(false);
	const submit = async (chosen: SendMode): Promise<void> => {
		const mode = chosen === "aside" && !asideFits ? "steer" : chosen;
		if (annotating || recording.current) return;
		// 打过码的原图还没在服务端登记好（或恢复还没存上）：不发送、不清草稿；存好后按那时的附件重新提交
		const saving = settleWithheld(threadId);
		if (saving) {
			setError(null);
			recording.current = true;
			try {
				await saving;
			} catch (e) {
				setError(e);
				return;
			} finally {
				recording.current = false;
			}
			flushSync(() => undefined);
			return submitRef.current(mode);
		}
		// 密钥还在等回答（粘贴的内容还没落进草稿）：不发送，焦点交给询问面板
		if (tok.pending) {
			tok.focusPrompt();
			return;
		}
		const sent = draftRef.current;
		const order = ++sendOrder;
		// 同一份草稿已在发送中（含重新挂载前由旧输入区发出、尚未应答的）：忽略重复提交
		const keys = sent.items.map((i) => i.key);
		// 选中的元素按内容计入（发出的正文里的边界是随机的，不能拿来比）
		const markerText = [
			sent.quote ? composeQuoted(sent.quote.text, sent.text) : sent.text,
			...(sent.artifactSelection
				? [JSON.stringify(sent.artifactSelection)]
				: []),
		].join("\n");
		const prev = getComposerDraft(threadId).inFlight;
		const same = isInFlightDraft(prev, markerText, keys) && !prev?.edited;
		if (deferred.current.length > 0) {
			// 组字中上一条已有结论：先改好输入框，剩下的正好是后写的那段就按这一下发出
			const rest = prev ? withoutSent(prev, sent.text) : sent.text;
			const edited = prev?.edited;
			runDeferred();
			flushSync(() => undefined);
			if (!edited && draftRef.current.text === rest && rest.trim())
				await submitRef.current(mode);
			return;
		}
		if (same && mode !== "abort_and_prompt") return;
		if (prev && sentStillShown(prev, sent.text)) {
			const why =
				mode === "abort_and_prompt"
					? "prevSendingStop"
					: connectionStore.getState().status === "open"
						? "prevSending"
						: "prevOffline";
			showToast({ id: "prev-sending", text: t(`composer.${why}`) });
			return;
		}
		ime.onBlur(); // 真要发了，就不再等组字结束
		forgetPutBack(threadId);
		const parsed = parseComposerInput(sent.text);
		// 占位一律按发出的那份草稿展开（正文、占位表、附件同一份快照；之后清草稿或改稿都不影响）
		const refs = attachmentRefs(sent.items);
		const expand = (s: string) => expandTokens(s, sent.tokens, refs);
		// 转录里认回占位时用输入框里的标签与编号（Core 的 richText 没带时）
		rememberSentTokens(sent.tokens);
		// 不带走附件的命令（bash、eval、btw、多数斜杠命令）：附件占位展开为空，不指向没发出去的附件
		const expandBare = (s: string) => expandTokens(s, sent.tokens);
		const asText =
			coordinator && coordinatorPlainText(parsed.kind, inSpace)
				? { kind: "text" as const, text: sent.text.trim() }
				: parsed;
		setError(null);
		setBlocked(null);
		// 连接断了：普通消息先留在本页，恢复后按先后发出，之前可以取消（见 `sendQueued`）
		const offline = isReconnecting();
		// orb 搬迁（M37）期间消息类命令由服务端暂存、搬完才下发：放进排队条标「搬迁完成后发送」；引导（steer）照常直达 agent
		const swapping = swapActive(threadOrbNow(threadId)?.swap);
		// 工作区已保存（M39）：消息由服务端暂存并触发恢复，恢复后下发，排队条标「恢复后发送」；没有在跑的 agent 可引导，
		// 引导按普通消息发
		const restoring =
			getThreadStore(threadId).getState().thread?.workspace !== undefined;
		// 「中断并发送」只在有回合可中断时才中断；搬迁、恢复期间与空闲时按普通消息发
		const sendMode: SendMode =
			(restoring && (mode === "steer" || mode === "aside")) ||
			(mode === "abort_and_prompt" &&
				(restoring ||
					swapping ||
					!isThreadBusy(getThreadStore(threadId).getState())))
				? "prompt"
				: mode;
		/** 发出普通消息；「中断并发送」没有中断成时返回假（已告诉用户，消息没有发出，留在输入框）。 */
		const deliver = async (frame: OmpCommand, timeout?: number) => {
			if (frame.type === "abort_and_prompt")
				return (await stopRun(threadId, frame, timeout)) !== undefined;
			await realtime.cmd(threadId, frame, timeout);
			return true;
		};
		// 引导 / 排队 / 暂存：发送后立即在输入框上方排队条中可见、清空输入区；服务端广播权威 `queue_update`（暂存的是
		// 搬完下发）后自动无缝接管，发送失败则撤回乐观项并放回草稿。
		const sendQueued = async (
			lane: "steering" | "followUp",
			outText: string,
			frame: OmpCommand,
			held: HeldReason | undefined,
		) => {
			// 在 reset 清空附件之前定下时限
			const timeout = sendTimeout(
				held === "restore" || restoring
					? RESTORE_HOLD_TIMEOUT_MS
					: held
						? SWAP_HOLD_TIMEOUT_MS
						: undefined,
			);
			let cancel = () => {};
			const optAttachments = sent.items
				.filter((i) => isSendable(i) && (i.attachment || i.libraryFile))
				.map((i) => ({
					id: i.attachment?.id ?? i.libraryFile?.id,
					name: i.name,
					size: i.size,
					mime: i.attachment?.mime ?? i.libraryFile?.mime,
				}));
			const optId = addOptimisticQueue(
				threadId,
				lane,
				outText,
				att.contents,
				optAttachments,
				held,
				held === "offline" ? () => cancel() : undefined,
			);
			takeSent(sent, marker);
			try {
				await realtime.cmd(
					threadId,
					frame,
					timeout,
					false,
					held === "offline"
						? (c) => {
								if (c) cancel = c;
								else releaseOptimisticQueue(threadId, optId);
							}
						: undefined,
				);
				// 旁问受理后有自己的卡片，不进 agent 的排队
				if (mode === "aside") return removeOptimisticQueue(threadId, optId);
				settleOptimisticQueue(threadId, optId);
				// 若发送瞬间 agent 恰好变为空闲并直接消费、不再推送 `queue_update`，兜底清理避免残留
				setTimeout(() => removeOptimisticQueue(threadId, optId), 1500);
			} catch (e) {
				removeOptimisticQueue(threadId, optId);
				if (!keptElsewhere(e)) afterIme(() => restoreDraft(sent, order));
				throw e;
			}
		};
		setKeptFor(null);
		setLeft([]);
		if (att.uploading && parsed.kind !== "bash" && parsed.kind !== "eval") {
			setError(new Error(t("attachments.waitUpload")));
			return;
		}
		const takesAttachments = () => {
			if (asText.kind !== "slash") return true;
			const action = resolveSlashText(threadId, asText.text);
			return !action || carriesAttachments(action);
		};
		if (
			missing.names.length > 0 &&
			["empty", "text", "queue", "slash"].includes(asText.kind) &&
			takesAttachments()
		) {
			if (asText.kind !== "empty" || att.hasFiles) setBlocked(mode);
			return;
		}
		// 一个模型都没有：不发送，内容留在输入框（斜杠命令、bash 等不一定用模型，照常交出去）
		if (
			!modelChecked.current &&
			!modelGate.known() &&
			(asText.kind === "text" ||
				asText.kind === "queue" ||
				(asText.kind === "empty" && att.hasFiles))
		) {
			recording.current = true;
			const lacks = await modelGate.stillLacks();
			recording.current = false;
			if (lacks) {
				setError(new Error(t("setup.needModel")));
				return;
			}
			flushSync(() => undefined);
			// 核对期间改过内容：留给主人自己再按一次，不替他把后写的发出去
			const now = draftRef.current;
			if (
				now.text !== sent.text ||
				now.items !== sent.items ||
				now.quote !== sent.quote ||
				now.artifactSelection !== sent.artifactSelection
			)
				return;
			modelChecked.current = true;
			try {
				return await submitRef.current(mode);
			} finally {
				modelChecked.current = false;
			}
		}
		// 只剩打码未完成的原图（占位展开为空）：不发一条空消息
		if (
			!att.hasFiles &&
			!sent.quote &&
			!sent.artifactSelection &&
			sent.items.some((i) => i.withheld) &&
			expand(sent.text).trim() === ""
		) {
			setError(new Error(t("attachments.withheldOnly")));
			return;
		}
		const marker: InFlightDraft = {
			text: markerText,
			body: sent.text,
			keys,
			end: sent.text.length,
		};
		patchComposerDraft(threadId, { inFlight: marker });
		/** 发出普通消息时认领这一版草稿（跨设备同步）：帧上带 `orynDraft`；结束后在 finally 里恢复同步。 */
		let claimed: ComposerClaim | undefined;
		const withClaim = <F extends OmpCommand>(frame: F): F => {
			claimed = claimComposerSend(threadId, {
				text: sent.text,
				tokens: sent.tokens,
				attachments: syncedAttachments(sent.items),
				kept: syncedAttachments(sent.items.filter((i) => !isSendable(i))),
			});
			return claimed.claim ? { ...frame, orynDraft: claimed.claim } : frame;
		};
		try {
			if (parsed.kind === "empty") {
				if (!att.hasFiles) return;
				// 主人改为直接打字：挂起等待作答的视图调用先以「改用文字回复」结束，消息随后送达（C5）
				dismissViewAwaits(threadId);
				if (hasUnsavedDrafts(threadId)) await flushDraftSaves(threadId);
				// 有在途的草稿保存才等它落地（认领基于它写入后的版本）；否则发送保持同步。断线时不等：它可能一直没有结果
				const saving = settleComposerSave(threadId);
				if (saving && !offline) await saving;
				const outText = outgoing("", sent);
				const frame = withClaim(
					promptFrame(
						sendMode,
						outText,
						att.contents,
						att.attachmentIds,
						att.fileIds,
					),
				);
				const held: HeldReason | undefined =
					offline && sendMode !== "abort_and_prompt"
						? "offline"
						: restoring
							? "restore"
							: swapping && mode !== "steer"
								? "swap"
								: undefined;
				if (sendMode === "steer" || sendMode === "follow_up" || held) {
					await sendQueued(
						sendMode === "steer" ? "steering" : "followUp",
						outText,
						frame,
						held,
					);
					return;
				}
				if (await deliver(frame, sendTimeout())) takeSent(sent, marker);
				return;
			}
			if (
				asText.kind === "resume" &&
				!att.hasFiles &&
				!sent.quote &&
				!sent.artifactSelection &&
				mode !== "follow_up"
			) {
				await realtime.cmd(threadId, { type: "resume" });
				resetIfUnchanged(sent, false);
				return;
			}
			if (asText.kind === "bash") {
				const command = expandBare(asText.command);
				await runCommand(
					sent,
					order,
					asText.excludeFromContext
						? { type: "bash", command, excludeFromContext: true }
						: { type: "bash", command },
				);
				return;
			}
			if (asText.kind === "eval") {
				const code = expandBare(asText.code);
				await runCommand(
					sent,
					order,
					asText.excludeFromContext
						? {
								type: "eval",
								language: "python",
								code,
								excluded: true,
							}
						: { type: "eval", language: "python", code },
				);
				return;
			}
			if (asText.kind === "btw") {
				const action: SlashAction = asText.question
					? { kind: "ask_btw", question: expandBare(asText.question) }
					: { kind: "open_btw" };
				await runSlash(action, mode, "/btw");
				if (sent.items.length > 0) {
					clearTextIfUnchanged(sent);
					setKeptFor("/btw");
				} else resetIfUnchanged(sent, false);
				return;
			}
			if (asText.kind === "slash") {
				const full = resolveSlashText(threadId, expand(asText.text));
				const action =
					full && !carriesAttachments(full)
						? resolveSlashText(threadId, expandBare(asText.text))
						: full;
				if (action) {
					const name = asText.text.trim().split(/\s/)[0] ?? asText.text;
					await runSlash(action, mode, name);
					if (sent.items.length > 0 && !carriesAttachments(action)) {
						clearTextIfUnchanged(sent);
						setKeptFor(name);
					} else resetIfUnchanged(sent, false);
					return;
				}
			}
			// 主人改为直接打字：挂起等待作答的视图调用先以「改用文字回复」结束，消息随后送达（C5）
			dismissViewAwaits(threadId);
			if (hasUnsavedDrafts(threadId)) await flushDraftSaves(threadId);
			const effectiveMode: SendMode =
				asText.kind === "queue" ? "follow_up" : sendMode;
			const body = expand(
				asText.kind === "text" || asText.kind === "queue"
					? asText.text
					: sent.text.trim(),
			);
			const saving = settleComposerSave(threadId);
			if (saving && !offline) await saving;
			const outText = outgoing(body, sent);
			const frame = withClaim(
				promptFrame(
					effectiveMode,
					outText,
					att.contents,
					att.attachmentIds,
					att.fileIds,
				),
			);
			const held: HeldReason | undefined =
				offline && effectiveMode !== "abort_and_prompt"
					? "offline"
					: restoring
						? "restore"
						: swapping && effectiveMode !== "steer" && effectiveMode !== "aside"
							? "swap"
							: undefined;
			if (
				effectiveMode === "steer" ||
				effectiveMode === "aside" ||
				effectiveMode === "follow_up" ||
				held
			) {
				await sendQueued(
					effectiveMode === "steer" || effectiveMode === "aside"
						? "steering"
						: "followUp",
					outText,
					frame,
					held,
				);
				return;
			}
			// agent 未就绪（orb 冻结 / 唤醒中、agent 启动中）时命令在服务端排队，agent 接下才应答：消息先以「发送中」气泡
			// 进转录、输入区立即清空，对应的 user 条目到达时气泡由转录清除。就绪的 agent 几毫秒内应答，不闪气泡，
			// 仍是应答后清空。未识别的斜杠命令照原文交给 agent，可能不产生 user 条目，不走气泡
			const ts = getThreadStore(threadId).getState();
			const bubble =
				asText.kind === "text" && !agentQueryable(ts)
					? addPendingPrompt(threadId, body, ts.lastSeq)
					: undefined;
			// 在 reset 清空附件之前定下时限。agent 没就绪时消息已由服务端落库、就绪后照样下发，唤醒再慢也不当成失败放回来
			const timeout = sendTimeout(bubble && SWAP_HOLD_TIMEOUT_MS);
			if (bubble === undefined) {
				if (await deliver(frame, timeout)) takeSent(sent, marker);
				return;
			}
			// 草稿离开输入区后，在途标记不再拦重复提交（再输入同样的文字是新的一条）
			takeSent(sent, marker);
			try {
				if (!(await deliver(frame, timeout))) {
					removePendingPrompts(threadId, [bubble]);
					afterIme(() => restoreDraft(sent, order));
				}
			} catch (e) {
				removePendingPrompts(threadId, [bubble]);
				if (!keptElsewhere(e)) afterIme(() => restoreDraft(sent, order));
				throw e;
			}
		} catch (e) {
			// 输入区里还是它时清空（等待期间的新输入留着）
			if (keptElsewhere(e)) takeSent(sent, marker);
			// 别的设备打过码、本机还没收到：取回记录，附件条上标出是哪张
			// （无法确认送达的那条可能就是因为打码撤回过）
			if (
				e instanceof OmpCommandError &&
				(e.code === "attachment_withheld" ||
					e.code === "draft_send_unconfirmed" ||
					e.code === "send_returned")
			)
				refreshComposer(threadId);
			// 主人自己取消、取回的不算出错
			if (
				!(
					e instanceof OmpCommandError &&
					(e.code === "cancelled" ||
						(e.code === "send_returned" && isReturning(threadId)))
				)
			)
				setError(e);
		} finally {
			afterIme(() => {
				if (getComposerDraft(threadId).inFlight === marker)
					patchComposerDraft(threadId, { inFlight: null });
				claimed?.end();
			});
		}
	};

	const submitRef = useRef(submit);
	submitRef.current = submit;

	/** 去掉没加上的附件与找不到文件的占位，其余照发。 */
	const sendWithoutMissing = (mode: SendMode) => {
		tok.dropAttachmentTokens(missing.keys);
		for (const key of missing.keys) discardAttachment(key);
		clearDraftHistory(threadId);
		flushSync(() => undefined);
		void submitRef.current(mode);
	};

	const pick = (entry: MenuEntry) => {
		setText(entry.insert);
		if (entry.submit) {
			setText(entry.insert.trim());
			setMenuDismissed(true);
		}
		ref.current?.focus();
	};

	// 主线与放大编辑层里看不到发送前压缩的标记，也就不接管退格
	const cancellableCompaction =
		usePendingCompaction(threadId) !== null && !mainline && !expanded;

	const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
		if (ime.shouldIgnoreKeyDown(e)) return;
		if (mention.onKeyDown(e)) return;
		if (tok.onKeyDown(e)) return;
		if (refMenu.onKeyDown(e)) return;
		if (menuOpen && entries.length > 0) {
			if (e.key === "ArrowDown") {
				e.preventDefault();
				setActive((a) => (a + 1) % entries.length);
				return;
			}
			if (e.key === "ArrowUp") {
				e.preventDefault();
				setActive((a) => (a - 1 + entries.length) % entries.length);
				return;
			}
			if (
				e.key === "Tab" ||
				(e.key === "Enter" &&
					!e.shiftKey &&
					entries[active] &&
					text.trim() !== entries[active]?.insert.trim())
			) {
				e.preventDefault();
				const entry = entries[active];
				if (entry) pick(entry);
				return;
			}
		}
		if (menuOpen && e.key === "Escape") {
			e.preventDefault();
			setMenuDismissed(true);
			return;
		}
		// 放大编辑层里 Esc 收起（菜单先吃掉 Esc；组字中的 Esc 在入口已被忽略）
		if (expanded && e.key === "Escape") {
			e.preventDefault();
			toggleExpanded(false);
			return;
		}
		// 空输入框里在开头按退格：先移除引用，其次是选中的元素（与删掉一个字符同一个手势）
		if (
			(quote || artifactSelection) &&
			e.key === "Backspace" &&
			text === "" &&
			!e.nativeEvent.isComposing
		) {
			e.preventDefault();
			if (quote) clearQuote();
			else clearSelection();
			return;
		}
		// 光标在最前（没有可删的字）按退格：取消发送前的那次压缩，与 omp 终端同一手势。
		// 按住退格清空草稿时的连发不算。
		if (
			cancellableCompaction &&
			e.key === "Backspace" &&
			!e.repeat &&
			!e.nativeEvent.isComposing &&
			e.currentTarget.selectionStart === 0 &&
			e.currentTarget.selectionEnd === 0
		) {
			e.preventDefault();
			void cancelPendingCompaction(threadId);
			return;
		}
		// 下一条消息预测：在菜单之后处理（菜单先吃掉 Tab），只认无修饰键的 Tab / →，从不发送。
		// 按键时再以输入框为准确认光标折叠在末尾（caret 状态在 keyup 后才更新，且不含选区）。
		const el = e.currentTarget;
		if (
			!e.nativeEvent.isComposing &&
			!e.shiftKey &&
			!e.altKey &&
			!e.ctrlKey &&
			!e.metaKey &&
			el.selectionStart === el.selectionEnd &&
			el.selectionEnd >= el.value.length
		) {
			if (e.key === "Tab" && predicted.cycle) {
				e.preventDefault();
				acceptPrediction(predicted.cycle.next);
				return;
			}
			if ((e.key === "Tab" || e.key === "ArrowRight") && ghost) {
				e.preventDefault();
				reportAccepted(ghost.choice);
				acceptPrediction(ghost.choice);
				return;
			}
		}
		const decision = composerKeyAction(
			e.nativeEvent,
			busy || ((stoppable || canReturn) && e.key === "Escape"),
			escAt.current,
			Date.now(),
			text.trim() === "",
		);
		escAt.current = decision.escAt;
		switch (decision.action) {
			case "abort": {
				e.preventDefault();
				if (canReturn) {
					void returnWaiting(threadId);
					return;
				}
				if (hasQueuedMessages(threadId)) {
					void stopRun(threadId, { type: "abort_and_restore_queue" }).then(
						async (stopped) => {
							if (!stopped) return;
							const res = stopped.data;
							// 按回退的规则拆：附件块还原成附件，随消息发送的内联图片一并放回
							const { texts, items } = await splitRestoredDrafts(
								threadId,
								[...(res.steering ?? []), ...(res.followUp ?? [])].map((m) => ({
									editorText: m.text,
									editorImages: m.images,
								})),
							);
							const restored = texts.filter((s) => s.length > 0).join("\n");
							if (restored) {
								const cur = getComposerDraft(threadId).text;
								setText(cur.trim() ? `${restored}\n${cur}` : restored);
							}
							addRestoredAttachments(threadId, items);
						},
					);
				} else {
					void stopRun(threadId, { type: "abort" });
				}
				return;
			}
			case "rewind":
				// 离散输入的更新同步提交、effect 也同步执行：对话框在这次 keydown 冒泡到 window 之前就挂上了
				e.preventDefault();
				e.stopPropagation();
				uiStore.getState().open({ kind: "rewind" });
				return;
			case "prompt":
			case "steer":
			case "follow_up":
			case "abort_and_prompt":
				e.preventDefault();
				void submit(decision.action === "steer" ? busyMode : decision.action);
				// 从放大编辑层发出：发出后回到输入坞
				if (expanded) toggleExpanded(false);
				return;
			default:
				return;
		}
	};

	// 已经改动过的立即显示；原样留着的过 300ms 还没应答才显示，平常发送不闪一下
	const [slowSend, setSlowSend] = useState(false);
	useEffect(() => {
		if (!inFlight) return;
		const timer = setTimeout(() => setSlowSend(true), 300);
		return () => {
			clearTimeout(timer);
			setSlowSend(false);
		};
	}, [inFlight]);
	const waiting =
		inFlight !== null &&
		(slowSend || text !== inFlight.body) &&
		sentStillShown(inFlight, text);
	// 上传未完成、密钥还在等回答时不能发送（否则附件 / 粘贴会被悄悄漏掉）；出错的文件不随消息发送
	const canSend =
		!disabled &&
		!annotating &&
		!att.uploading &&
		!tok.pending &&
		(text.trim() !== "" || att.hasFiles);
	// 普通线程：输入框在上、工具行在下，文字离边 20px（32px 大圆角下不贴弧线），与首页托盘同一套内边距。
	// 主线只剩附件与发送：附件、输入框、发送排成一行，输入框随内容长高时两侧按键贴底
	const inputPad = mainline ? "px-1.5 py-1.5" : INPUT_PAD;
	const attach = canAttach && (
		<AttachButton
			onFiles={(files) => void att.addFiles(files)}
			onInsertSecret={() => tok.openSecretDialog()}
			onLearnDemo={
				assistant ? (file) => queueLearnFromDemo(threadId, file) : undefined
			}
		/>
	);
	const bashStop = bashRunning && (
		<button
			type="button"
			className="inline-flex h-[30px] shrink-0 items-center gap-1.5 rounded-md px-2 text-muted text-xs hover:bg-hover"
			onClick={() =>
				void realtime
					.cmd(threadId, { type: "abort_bash" })
					.catch((e: unknown) =>
						showToast({
							tone: "err",
							text: t("stopRun.failed", { reason: describeError(e, t) }),
						}),
					)
			}
		>
			<Spinner size={11} />
			{t("composer.abortBash")}
		</button>
	);
	// 忙碌时怎样发放在发送钮旁的菜单里，不必记按键：普通线程选的方式会记住，按钮上一直写着这一条实际怎样发；
	// 协调对话没有旁问，点一项就按它发一次
	// 命令、`->` 排队、继续等有自己的执行方式，不按这里选的发；没写内容时也没有可选的
	const busyLabel = t(BUSY_LABEL[busyMode]);
	const canPickSend =
		canSend && (att.hasFiles || text.trim() !== "") && plainText;
	const sendAs = [
		...(coordinator
			? []
			: [{ mode: "aside", label: t("composer.sendAside") } as const]),
		{ mode: "steer", label: t("composer.sendSteer") },
		{ mode: "follow_up", label: t("composer.sendQueue") },
		{ mode: "abort_and_prompt", label: t("composer.sendInterrupt") },
	] as const;
	const sendCombo = (mode: SendMode) => {
		// 普通线程的发送键按选中的方式发（见 `busyMode`）；没选中的引导与旁问没有单独的键
		const action = coordinator || mode !== busySend ? mode : "steer";
		if (!coordinator && action === "steer" && mode !== busySend) return;
		const combo = composerShortcuts(sendKey).find((s) => s.action === action)
			?.combos[0];
		return combo && formatCombo(combo);
	};
	const sendKeys = (
		<>
			{stoppable && !canReturn && (
				<IconButton
					icon="stop"
					label={t(stopping ? "stopRun.stopping" : "composer.abort")}
					aria-busy={stopping}
					className={stopping ? "animate-pulse" : undefined}
					onClick={() => void stopRun(threadId, { type: "abort" })}
				/>
			)}
			{canReturn && (
				<IconButton
					icon="stop"
					label={t("waiting.stop")}
					pending={returning}
					onClick={() => void returnWaiting(threadId)}
				/>
			)}
			<SendKey
				label={busy ? busyLabel : t("composer.send")}
				disabled={!canSend}
				waiting={waiting}
				onClick={() => {
					void submit(busy ? busyMode : "prompt");
					if (expanded) toggleExpanded(false);
				}}
			/>
			{/* 工作中一直占着位置：发出后不让停止钮挪到发送钮原来的地方，连点两下不会误停 */}
			{busy && (
				<Menu
					side="top"
					className="flex shrink-0"
					items={sendAs.map(({ mode, label }) => ({
						key: mode,
						label:
							mode === "aside" ? (
								<span className="block whitespace-normal py-0.5">
									{label}
									<span className="block text-2xs text-faint">
										{t("composer.sendAsideHint")}
									</span>
								</span>
							) : (
								label
							),
						hint: coarse ? undefined : sendCombo(mode),
						checked:
							coordinator || mode === "abort_and_prompt"
								? undefined
								: mode === busySend,
						disabled: mode === "abort_and_prompt" && !canPickSend,
						onSelect: () => {
							if (!coordinator && mode !== "abort_and_prompt") {
								setBusySend(mode);
								if (!coarse) ref.current?.focus({ preventScroll: true });
								return;
							}
							void submit(mode);
							if (expanded) toggleExpanded(false);
							else if (!coarse) ref.current?.focus({ preventScroll: true });
						},
					}))}
					trigger={(p) => (
						<button
							type="button"
							aria-label={t("composer.sendAs")}
							title={t("composer.sendAs")}
							disabled={coordinator && !canPickSend}
							className="inline-flex h-8 min-w-6 items-center justify-center gap-0.5 rounded-md px-1 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg disabled:pointer-events-none disabled:opacity-45 pointer-coarse:min-w-9"
							{...p}
						>
							{!coordinator && busyLabel}
							<Icon name="chevronDown" size={13} />
						</button>
					)}
				/>
			)}
		</>
	);
	const expandKey = (
		<IconButton
			icon="maximize"
			label={t("composerExpand.open")}
			disabled={disabled}
			onClick={() => toggleExpanded(true)}
		/>
	);
	// 补全菜单与密钥询问：相对输入坞（或放大编辑层的底栏）向上弹出
	const popovers = (
		<>
			{menuOpen && (
				<CommandMenu
					entries={entries}
					usage={menu.usage}
					active={active}
					onPick={pick}
				/>
			)}
			{refMenu.open && (
				<RefMenu
					entries={refMenu.entries}
					active={refMenu.active}
					pending={refMenu.pending}
					repo={refMenu.repo}
					onPick={refMenu.pick}
				/>
			)}
			{mention.element}
			{/* 密钥询问停靠在输入框上方（不弹窗） */}
			{tok.dialogs}
		</>
	);
	/* 幽灵字叠在输入框上方，排版与输入框一致；只有灰色部分接收点击（触屏没有 Tab，点一下插入） */
	const inputBlock = (
		<div
			className={
				expanded
					? "relative flex min-h-0 flex-1 flex-col"
					: mainline
						? "relative min-w-0 flex-1"
						: "relative"
			}
		>
			<RefHighlight
				text={text}
				inputRef={ref}
				className={`${inputPad} text-[14px] leading-5`}
			/>
			<TokenHighlight
				text={text}
				tokens={tokens}
				inputRef={ref}
				disabled={disabled}
				className={`${inputPad} text-[14px] leading-5`}
			/>
			<textarea
				ref={ref}
				rows={1}
				value={text}
				disabled={disabled}
				data-draft-kept=""
				aria-label={t("composer.label")}
				aria-describedby={ghost ? ghostHintId : undefined}
				placeholder={
					ghost && text === ""
						? ""
						: busy
							? t(
									asking
										? "composer.placeholderAsk"
										: BUSY_PLACEHOLDER[busyMode],
								)
							: t("composer.placeholder")
				}
				className={`${composerInputClass(expanded, inputPad, mainline ? "min-h-8" : undefined)} ${MIRRORED_INPUT}`}
				onChange={(e) => {
					// 红字说的是改之前的内容，改了就不再成立
					if (error) setError(null);
					// 编辑让某附件的最后一个占位消失时一并移除附件
					tok.onEdit(e.target.value, (e.nativeEvent as InputEvent).isComposing);
					setCaret(e.target.selectionStart);
					setMenuDismissed(false);
					setInserted(null);
				}}
				onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
				onKeyUp={(e) => setCaret(e.currentTarget.selectionStart)}
				onKeyDown={onKeyDown}
				onCompositionStart={ime.onCompositionStart}
				onCompositionEnd={() => {
					ime.onCompositionEnd();
					setTimeout(runDeferred);
				}}
				onBlur={() => {
					ime.onBlur();
					setTimeout(runDeferred);
				}}
				onScroll={(e) => {
					if (ghostRef.current)
						ghostRef.current.scrollTop = e.currentTarget.scrollTop;
				}}
				onPaste={(e) => {
					const files = canAttach ? [...e.clipboardData.files] : [];
					if (files.length > 0) {
						e.preventDefault();
						void att.addFiles(files);
						return;
					}
					tok.onPaste(e);
				}}
			/>
			{(ghost || argHint) && (
				<div
					ref={ghostRef}
					aria-hidden
					data-testid={ghost ? "composer-ghost" : "composer-arg-hint"}
					className={`pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words ${inputPad} text-[14px] leading-5`}
				>
					<span className="invisible">{text}</span>
					{ghost ? (
						// biome-ignore lint/a11y/useKeyWithClickEvents: 键盘用 Tab / → 接受，这里只给指针与触屏
						// biome-ignore lint/a11y/noStaticElementInteractions: 同上，幽灵字本身对辅助技术隐藏，说明见 aria-describedby
						<span
							className="pointer-events-auto cursor-text text-faint"
							// 不抢输入框焦点
							onMouseDown={(e) => e.preventDefault()}
							onClick={() => {
								reportAccepted(ghost.choice);
								acceptPrediction(ghost.choice);
							}}
						>
							{ghost.suffix}
						</span>
					) : (
						<span className="text-faint">{argHint}</span>
					)}
				</div>
			)}
			{ghost && (
				<span id={ghostHintId} className="sr-only">
					{t("composer.prediction", { text: ghost.choice })}
				</span>
			)}
		</div>
	);
	const leftNames = att.items
		.filter((i) => left.includes(i.key))
		.map((i) => i.name)
		.join(t("attachments.nameSep"));

	return (
		<div
			ref={rootRef}
			className="relative"
			{...(dropHandledByParent ? {} : fileDrop.bind)}
		>
			{!dropHandledByParent && (
				<FileDropOverlay active={fileDrop.dragging} compact />
			)}
			<RoleTrack threadId={threadId} anchorRef={rootRef} />
			{!expanded && popovers}
			<RecallNotices threadId={threadId} />
			<WaitingBar threadId={threadId} />
			<NoModelBar />
			<ComposerConflicts threadId={threadId} inputRef={ref} />
			{quote && (
				<QuoteStrip
					text={quote.text}
					onRemove={() => {
						clearQuote();
						ref.current?.focus({ preventScroll: true });
					}}
				/>
			)}
			{artifactSelection && (
				<SelectionChip
					selection={artifactSelection}
					onRemove={() => {
						clearSelection();
						ref.current?.focus({ preventScroll: true });
					}}
				/>
			)}
			<AttachmentStrip
				items={att.items}
				kept
				onRemove={removeAttachment}
				onRetry={att.retry}
				onAnnotate={openAnnotator}
				review={att.review}
				extra={
					cards.length > 0 ? (
						<TokenCards
							tokens={cards}
							onOpen={tok.openPaste}
							onRemove={tok.removeToken}
						/>
					) : undefined
				}
			/>
			<RedactedHistoryNotes threadId={threadId} items={att.items} />
			<SuggestionStrip items={strip} onPick={pickSuggestion} inputRef={ref} />
			<div
				data-testid={mainline ? "composer-row" : undefined}
				className={mainline ? "flex items-end gap-1 p-2.5" : "contents"}
			>
				{mainline && attach && (
					<div className="flex h-8 shrink-0 items-center">{attach}</div>
				)}
				{expanded ? mainline && <div className="min-w-0 flex-1" /> : inputBlock}
				{mainline && (
					<div className="flex h-8 shrink-0 items-center">
						{bashStop}
						{expandKey}
						{sendKeys}
					</div>
				)}
			</div>
			{expanded && (
				<ExpandedEditor
					onCollapse={() => toggleExpanded(false)}
					footer={
						<>
							{popovers}
							{bashStop}
							{sendKeys}
						</>
					}
				>
					{inputBlock}
				</ExpandedEditor>
			)}
			{annotating && (
				<ImageAnnotator
					key={annotating.base ? "copy" : "item"}
					src={annotating.src}
					name={annotating.name}
					canRedact
					notice={
						<ImageHistoryNote
							threadId={threadId}
							refs={annotating.refs}
							src={annotating.src}
							item={att.items.find((i) => i.key === annotating.key)}
						/>
					}
					origin={annotating.origin}
					resumes={annotating.interrupted.length > 0}
					onUseOriginal={
						annotating.base
							? () => {
									withdrawRedaction();
									openAnnotator(annotating.key, true);
								}
							: undefined
					}
					onCancel={() => {
						if (annotating.refused) removeOriginal(annotating.key);
						closeAnnotator();
					}}
					onDone={finishAnnotation}
					// 副本被拒时原图已经移除，退出没有要决定的
					redactedExit={
						annotating.refused
							? undefined
							: {
									onRemove: () => {
										removeOriginal(annotating.key);
										closeAnnotator();
									},
									onKeep: () => {
										withdrawRedaction();
										closeAnnotator();
									},
								}
					}
					onRedactedChange={onRedactedChange}
				/>
			)}
			{/* ModeStrip 是 flex-1（基准 0）先让出空间、自己收进「更多」，仍放不下的选项才折到下一行 */}
			{!mainline && (
				<ComposerToolRow attach={attach} expand={expandKey} keys={sendKeys}>
					{!coordinator && <ModeStrip threadId={threadId} />}
					{bashStop}
					{/* 手机上模型名多截一点：agent 工作时多出停止钮，仍能一行放下，输入坞不随每轮工作忽高忽低。
					    主线的模型选择器在页头（同一时间只能有一处承载它） */}
					<span className="contents max-sm:[&>button]:max-w-32">
						<ModelChip threadId={threadId} />
					</span>
				</ComposerToolRow>
			)}
			{error !== null && error !== undefined && (
				<p role="alert" className="px-5 pb-2 text-err text-xs">
					{describeError(error, t)}
				</p>
			)}
			{blocked && missing.names.length > 0 && (
				<MissingAttachments
					names={missing.names}
					onSend={() => sendWithoutMissing(blocked)}
				/>
			)}
			{prefixAsText && (
				<p
					role="status"
					data-testid="composer-prefix-as-text"
					className="flex items-center gap-1.5 px-5 pb-2 text-muted text-xs"
				>
					<Icon name="info" size={13} aria-hidden className="shrink-0" />
					{t("composer.prefixAsText", { prefix: text.trimStart()[0] })}
				</p>
			)}
			{keptFor && att.items.length > 0 && !error && (
				<p
					role="status"
					className="flex items-center gap-1.5 px-5 pb-2 text-muted text-xs"
				>
					<Icon name="info" size={13} aria-hidden className="shrink-0" />
					{t("slash.attachmentsKept", { name: keptFor })}
				</p>
			)}
			{leftNames && !error && (
				<p
					role="status"
					className="flex items-start gap-1.5 px-5 pb-2 text-warn-ink text-xs"
				>
					<Icon name="info" size={13} aria-hidden className="mt-px shrink-0" />
					<span className="min-w-0 break-words">
						{t("attachments.notSent", { names: leftNames })}
					</span>
				</p>
			)}
			{/* 主线是聊天：不摆上下文、成本、速度这些技术读数，页脚只在轮换预测时出现 */}
			{(!mainline || predicted.cycle) && (
				<ComposerFooter>
					{!mainline && (
						<ContextReadout threadId={threadId} drafting={text !== ""} />
					)}
					{!coordinator && <ModeStatus threadId={threadId} />}
					{/* 放页脚而不放停止旁边：每一轮开始它都会消失，不能让停止按钮跟着移位、点空 */}
					{continuesSoon && (
						<span role="status" className="truncate text-muted">
							{t("stopRun.continuesSoon")}
						</span>
					)}
					<span className="flex-1" />
					{predicted.cycle && (
						<span
							role="status"
							className="shrink-0 tabular-nums"
							title={t("composer.predictionCycle")}
						>
							<span aria-hidden>⇥ </span>
							{predicted.cycle.index + 1}/{predicted.cycle.total}
							<span className="sr-only"> {t("composer.predictionCycle")}</span>
						</span>
					)}
					{!mainline && <SessionReadout threadId={threadId} />}
				</ComposerFooter>
			)}
		</div>
	);
});

/** 输入区上方的引用条：引用原文前两行 + 移除钮；发出时拼成引用块放在正文前面。 */
function QuoteStrip({
	text,
	onRemove,
}: {
	text: string;
	onRemove: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="px-3 pt-3" data-testid="composer-quote">
			<div className="flex items-start gap-2 rounded-lg border border-border bg-panel py-1.5 pr-1.5 pl-3 shadow-xs">
				<Icon
					name="quote"
					size={14}
					aria-hidden
					className="mt-[3px] shrink-0 text-faint"
				/>
				<p
					className="line-clamp-2 min-w-0 flex-1 whitespace-pre-wrap break-words text-muted text-xs leading-5"
					title={text}
				>
					<span className="sr-only">{t("composer.quoting")}</span>
					{text}
				</p>
				<button
					type="button"
					aria-label={t("composer.removeQuote")}
					title={t("composer.removeQuote")}
					className="inline-grid h-6 w-6 shrink-0 place-items-center rounded-md text-faint transition-colors hover:bg-hover hover:text-fg"
					onClick={onRemove}
				>
					<Icon name="close" size={12} />
				</button>
			</div>
		</div>
	);
}
