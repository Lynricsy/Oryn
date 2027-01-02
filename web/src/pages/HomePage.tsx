/**
 * 首页 = 新建对话框（居中玻璃卡，按最新 Amp）：提示词 + 附件（图片另带内联副本）；底部胶囊——对象（role 胶囊，Ctrl+S：
 * 全局助手 / cycleOrder 里的 role / 指定模型，以及思考强度；Ctrl+P / Shift+Ctrl+P 在 cycleOrder 的 role 间轮换，托盘上方浮出
 * 与线程页同一条角色轨）、执行位置（Ctrl+M）、浏览器 Profile（Ctrl+B，M8；只在新 orb
 * 且至少有一个 Profile 时出现）、项目（Ctrl+J）、发送。初始对象取首屏偏好（`settings/composer` 的 `defaultTarget`）。
 * 选全局助手（M13 R14–R16）：执行位置、项目、Profile 三个胶囊收起（不在 DOM 里），附件传进助手文件库，发送即新建
 * 助手对话（首条消息、文件、图片、所选模型都带上）并跳到 `/assistant/:id`；点阵染上助手色并呼吸、两侧的线上有光流向托盘。
 * 普通对象：新线程以所选 role 开场（`role`），或用指定的模型（`model`）；省略 provider / 类型时由控制面依次取项目默认、
 * orb_defaults、provider 默认。胶囊不写「默认」：执行位置与 Profile 直接显示、选中按同样规则解析出的实际值
 * （没改过时请求仍不带这些字段，换项目后跟着新项目的默认走）。
 * 项目弹层（`ProjectPickerPopover`）按最近一次提示排序，头尾固定只滚项目列表；底部「新建项目」弹出与 `/projects/new`
 * 同一份表单的对话框，创建成功即选中新项目，不离开首页。
 * 选的 Profile 被另一台运行中的 orb 占用（409 `profile_in_use`）时弹选择对话框，选「只读使用」或「接管」后带 `profileMode` 重发。
 * 执行位置的「Runners」分组（M11b）：选 runner 的目录（可带子路径、可新建 worktree）；目录已被别的线程占用
 * （409 `dir_in_use`）时弹对话框，选「新建 worktree」或「仍然共用」后重发。
 * 托盘背后是一层光场（.home-field），玻璃居中时也有东西可模糊；托盘中线以上铺一层渐隐点阵，两侧各一条渐变的线止于托盘边缘
 * （.home-horizon）。发送后托盘经 DockTray 连续变形到线程页底部输入坞。
 * 所选项目已绑定 GitHub 时（M14），键入 `#` 弹出该仓库的 issue / PR 候选，选中即作为 Markdown 附件加入（全局助手时不启用）。
 * 常用语（M47）：空输入框时托盘顶部是常用语小条（`SuggestionStrip`），点一下填入不发送；首页没有线程，不给习惯、不上报。
 * iOS 26+ 的 App 里（下沉侧栏布局）左上角的侧栏钮由原生 Liquid Glass 接管（lib/native-header.ts，与线程页的侧栏圆钮同一枚）：
 * 这时网页钮排成线程页那枚 44px 圆钮的位置与样子，登记成只有侧栏钮的 spec（key `home`）；原生显示稳了网页钮透明（仍可命中，
 * 遮挡探测靠它），被网页内容盖住时原生让位、网页钮当帧回来。没有原生页头（浏览器、Android、桌面、iOS < 26）时与以前完全相同。
 */
import {
	type CSSProperties,
	lazy,
	type ReactNode,
	Suspense,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { useBoxes } from "../api/box-queries";
import type { Schemas } from "../api/client";
import { useComposerSuggestions } from "../api/composer-queries";
import { useComposerPrefs } from "../api/identity-queries";
import { useProjectLinks } from "../api/project-links-queries";
import {
	useBrowserProfiles,
	useProjects,
	useProviders,
	useRunners,
	useSlashCommands,
} from "../api/queries";
import { hasOrbProvider, hasRunner, useModelGate } from "../api/setup-needs";
import { createAssistantConversation } from "../api/space-queries";
import { HomeWaiting } from "../components/attention/HomeWaiting";
import { useWaitingQueue } from "../components/attention/waiting-queue";
import { BoxOptions } from "../components/boxes/BoxOptions";
import { boxLabel } from "../components/boxes/box-model";
import {
	AttachButton,
	type AttachmentItem,
	attachmentRefs,
	missingAttachments,
	syncedAttachments,
} from "../components/composer/attachments-core";
import { ComposerConflicts } from "../components/composer/ComposerConflicts";
import { RedactedHistoryNotes } from "../components/composer/redaction-history";
import {
	useDraftAttachments,
	useDraftSync,
} from "../components/composer/useDraftAttachments";
import { SetupGuide } from "../components/SetupNeeds";
import { useRegisterActions } from "../lib/actions";

// 仅在首页实际添加附件时按需加载附件条（内含 ~396KB 文件图标表与灯箱）
const LazyAttachmentStrip = lazy(() =>
	import("../components/composer/AttachmentStrip").then((m) => ({
		default: m.AttachmentStrip,
	})),
);
// 只在项目弹层里点「新建项目」时按需加载（表单带字形目录与 GitHub 仓库选择器）
const LazyProjectCreateDialog = lazy(() =>
	import("./projects/ProjectCreateDialog").then((m) => ({
		default: m.ProjectCreateDialog,
	})),
);

import { useModelCatalog } from "../api/model-catalog-queries";
import {
	CommandMenu,
	type MenuEntry,
	useCommandMenu,
} from "../components/composer/CommandMenu";
import { morphToThread } from "../components/composer/DockTray";
import { ExpandedEditor } from "../components/composer/ExpandedEditor";
import { FileDropOverlay, useFileDrop } from "../components/composer/FileDrop";
import { HomeHeading } from "../components/composer/HomeHeading";
import { useMentionMenu } from "../components/composer/MentionMenu";
import { MissingAttachments } from "../components/composer/MissingAttachments";
import { PillButton, type PillText } from "../components/composer/PillButton";
import { ProjectPickerPopover } from "../components/composer/ProjectPickerPopover";
import {
	RefHighlight,
	RefMenu,
	useRefMenu,
} from "../components/composer/RefMenu";
import {
	RoleCapsule,
	reviewDoer,
	type Target,
	useRoleOptions,
} from "../components/composer/RoleCapsule";
import {
	FADE_MS,
	type Phase,
	type RailSlot,
	RoleRail,
} from "../components/composer/RoleRail";
import { SuggestionStrip } from "../components/composer/SuggestionStrip";
import { cardTokens, TokenCards } from "../components/composer/TokenCards";
import {
	MIRRORED_INPUT,
	TokenHighlight,
} from "../components/composer/TokenHighlight";
import { useComposerTokens } from "../components/composer/useComposerTokens";
import { useDraftUndo } from "../components/composer/useDraftUndo";
import {
	useExpandedInput,
	useGrowingInput,
} from "../components/composer/useGrowingInput";
import { useImageAnnotation } from "../components/composer/useImageAnnotation";
import {
	type ConflictChoice,
	ProfileConflictDialog,
} from "../components/desktop/ProfileConflictDialog";
import {
	type ProfileConflict,
	profileConflictOf,
} from "../components/desktop/profile-status";
import { BROWSE } from "../components/layout/useSection";
import {
	ChromeLead,
	ChromeTail,
	useChromeSides,
} from "../components/layout/WindowControls";
import { catalogPickerModels } from "../components/model-picker/ModelPicker";
import {
	type DirChoice,
	type DirConflict,
	DirInUseDialog,
	dirConflictOf,
} from "../components/runner/DirInUseDialog";
import {
	RunnerOptions,
	runnerExecutor,
	runnerPickInvalid,
	worktreeSlug,
} from "../components/runner/RunnerPicker";
import { addPendingPrompt } from "../components/transcript/pending-prompt";
import { Badge, BrandMark, ProjectBadge, Sheet } from "../components/ui/data";
import { ROUND_GLASS, ROUND_GLASS_HIDDEN } from "../components/ui/glass";
import { Icon } from "../components/ui/icons";
import { DockerBadge, typeHasDocker } from "../components/ui/OrbBadges";
import { Option, Popover, PopoverLabel } from "../components/ui/PickerPopover";
import {
	Button,
	describeError,
	IconButton,
	Spinner,
} from "../components/ui/primitives";
import { releaseSplash } from "../lib/boot-splash";
import { composerKeyAction } from "../lib/composer";
import { stripItems } from "../lib/composer-suggestions";
import {
	expandTokens,
	pruneTokens,
	tokensInText,
} from "../lib/composer-tokens";
import { formatOrbCpus, formatOrbMemory } from "../lib/format";
import { useImeComposition } from "../lib/ime";
import {
	effectiveLinkedSel,
	linkedProjectsField,
	toggleLinkedSel,
} from "../lib/linked-selection";
import { modalHosts } from "../lib/modal";
import { modelSelector } from "../lib/model-picker";
import {
	useHeaderCover,
	useHeaderTheme,
	useNativeHeaderActive,
	useNativeHeaderAvailable,
	useNativeHeaderPart,
	useSlotFrame,
} from "../lib/native-header";
import { resolveChecker, reviewBody } from "../lib/review-pick";
import { runnerBaseName } from "../lib/runner-path";
import { rememberSentTokens } from "../lib/sent-token-labels";
import {
	parseSlash,
	resolveSlash,
	type SlashContext,
	startModePrompt,
	TEXT_ONLY_START_MODES,
} from "../lib/slash";
import { commandIcon } from "../lib/slash-icons";
import {
	useBreakpoint,
	useSafeTop,
	useViewportSegments,
} from "../lib/viewport";
import type { RpcAvailableSlashCommand } from "../omp/types";
import { preloadRouteForPath, preloadThreadPage } from "../routes/preload";
import { createThread } from "../state/actions";
import {
	claimComposer,
	getComposerDraft,
	HOME_COMPOSER,
	patchComposerDraft,
	useComposerDraft,
	useSentEdits,
} from "../state/composer-drafts";
import {
	createFromHomeDraft,
	dropHomeSent,
	endHomeHandOver,
	type HomeSend,
	holdHomeSend,
	releaseHomeSend,
} from "../state/composer-sync";
import { clearDraftHistory } from "../state/draft-history";
import {
	getHomeChoice,
	keepHomePlace,
	patchHomeChoice,
	useHomeChoice,
} from "../state/home-choice";
import { isReconnecting, useConnection } from "../state/stores";
import { showToast } from "../state/toasts";
import {
	type HomeSeed,
	uiStore,
	useSidebarShown,
	useSidebarToggleShown,
	useUi,
} from "../state/ui";
import { settleWithheld } from "../state/withheld";

/** 点发送那一刻的首页草稿，与没有随消息发出的附件。 */
interface HomeDraft {
	sent: HomeSend;
	left: readonly AttachmentItem[];
}

type Pill = "executor" | "profile" | "project" | "role";

/**
 * 不指定 provider / 类型时新 orb 落到哪（与控制面 resolveTarget 同序）：provider 取项目默认 → `orb_defaults` →
 * 唯一可用的 provider；类型取项目默认 → `orb_defaults` → provider 的 `defaultType`。
 * 解析不出（provider 不存在或已停用、类型不在其类型表里）时为 undefined，这时控制面也会拒绝。
 */
function defaultNewOrb(
	list: Schemas["ProviderList"] | undefined,
	project: Schemas["Project"] | undefined,
): { provider: string; type: string } | undefined {
	if (!list) return undefined;
	const name = project?.defaultProvider || list.orbDefaults?.provider;
	const usable = list.providers.filter(
		(p) => !p.disabledAt && p.driver !== "runner",
	);
	const prov = name
		? list.providers.find((p) => p.name === name)
		: usable.length === 1
			? usable[0]
			: undefined;
	if (!prov || prov.disabledAt) return undefined;
	const type =
		project?.defaultOrbType || list.orbDefaults?.type || prov.defaultType;
	if (!type) return undefined;
	if (prov.orbTypes.length > 0 && !prov.orbTypes.some((t) => t.name === type))
		return undefined;
	return { provider: prov.name, type };
}

/** 焦点在输入框里（Ctrl+B 在这里切 Profile 弹层；别处由全局快捷键开关侧栏）。 */
function inEditable(target: EventTarget | null): boolean {
	return (
		target instanceof HTMLElement &&
		!!target.closest("input, textarea, select, [contenteditable]")
	);
}

/** 首页解析斜杠命令的上下文：还没有会话，开关类状态一律为关；orb 线程的 SSH 主机由 Oryn 管理。 */
const NEW_THREAD_SLASH_CONTEXT: SlashContext = {
	planModeEnabled: false,
	preciseModeEnabled: false,
	vibeEnabled: false,
	loopEnabled: false,
	agentsPaused: false,
	fastModeEnabled: false,
	slowModeEnabled: false,
	commands: [],
	sshManaged: true,
};

const COMMAND_SOURCES: Record<RpcAvailableSlashCommand["source"], true> = {
	builtin: true,
	skill: true,
	extension: true,
	custom: true,
	mcp_prompt: true,
	file: true,
};

/** `listSlashCommands` 的 `source` 是普通字符串：认得的来源才进菜单。 */
function isCommandSource(s: string): s is RpcAvailableSlashCommand["source"] {
	return Object.hasOwn(COMMAND_SOURCES, s);
}

/** 首次出场动效只在本次页面会话里第一次挂载首页时播放 */
let introPlayed = false;

export function HomePage(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const compact = bp === "compact";
	const you = useWaitingQueue().length;
	const sidebarToggle = useSidebarToggleShown();
	// 桌面 App 无系统标题栏：首页是最右侧（侧栏没展开时也是最左侧）的表面，页头承载窗口控件
	const chrome = useChromeSides();
	const sidebarShown = useSidebarShown(chrome.left !== null);
	const header =
		sidebarToggle ||
		(chrome.left !== null && !sidebarShown) ||
		chrome.right !== null;
	// iOS 原生页头（只在下沉侧栏布局里接管）：侧栏钮排成线程页那枚圆钮，交给原生画
	const segments = useViewportSegments();
	const nativeOk = useNativeHeaderAvailable();
	const nativeLead = nativeOk && compact && segments === null && sidebarToggle;
	const safeTop = useSafeTop();
	const native = useNativeHeaderActive() && nativeLead;
	const headRef = useRef<HTMLElement>(null);
	const leadRef = useRef<HTMLButtonElement>(null);
	const probeRef = useRef<HTMLSpanElement>(null);
	// 探针只在 nativeOk 时挂载（见下方 probeRef）：它由假变真时要重读调色板
	const headTheme = useHeaderTheme(probeRef, nativeOk);
	const leadFrame = useSlotFrame(leadRef, nativeLead);
	useHeaderCover(
		headRef,
		true,
		useUi((s) => nativeLead && s.sidebarOpen),
	);
	useNativeHeaderPart(
		"theme",
		headTheme && {
			...headTheme,
			text: { back: t("common.back"), close: t("common.close") },
		},
		nativeLead,
	);
	useNativeHeaderPart(
		"lead",
		leadFrame && {
			frame: leadFrame,
			label: t("nav.sidebar"),
			key: "home",
			onTap: () => uiStore.getState().toggleSidebar(),
		},
		nativeLead,
	);
	const providers = useProviders();
	const ownMachines = useRunners(false);
	const modelGate = useModelGate();
	const projects = useProjects();
	const profiles = useBrowserProfiles();
	const prompt = useComposerDraft(HOME_COMPOSER, (d) => d.text);
	const tokens = useComposerDraft(HOME_COMPOSER, (d) => d.tokens);
	const setPrompt = (text: string) =>
		patchComposerDraft(HOME_COMPOSER, {
			text,
			tokens: pruneTokens(text, tokens),
		});
	const [pill, setPill] = useState<Pill | null>(null);
	const executorRef = useRef<HTMLButtonElement>(null);
	const profileRef = useRef<HTMLButtonElement>(null);
	const projectRef = useRef<HTMLButtonElement>(null);
	const {
		projectId,
		executor,
		runner: runnerPick,
		box: boxPick,
		profile: profilePick,
		linked: linkedPick,
		target: picked,
		review,
	} = useHomeChoice();
	const boxes = useBoxes(pill === "executor" || boxPick !== null);
	// 项目弹层里的「新建项目」对话框；创建成功即选中新项目
	const [creatingProject, setCreatingProject] = useState(false);
	// 从项目待办派发（种子带 todoId）：建线程时带上，服务端把待办挂到新线程。换了项目或改发给全局助手就不关联
	const [seedTodo, setSeedTodo] = useState<{
		id: string;
		projectId: string;
		title: string;
	} | null>(null);
	// 从 Space 协调对话 `/new` 过来（种子带 space）：建出的线程加入该 Space。改发给全局助手就不带
	const [seedSpace, setSeedSpace] = useState<HomeSeed["space"] | null>(null);
	// 还没在 role 胶囊里选对象时跟随首屏偏好（偏好没读到或读取失败时是 default role）
	const prefs = useComposerPrefs();
	const target: Target =
		picked ??
		(prefs.data?.defaultTarget === "assistant"
			? { kind: "assistant" }
			: { kind: "role", role: "default" });
	const assistantTarget = target.kind === "assistant";
	const linkedTodo =
		seedTodo && projectId === seedTodo.projectId && !assistantTarget
			? seedTodo
			: null;
	// 关联仓库（M53）：只有新 orb 的工作线程能选；没动过时按缺省挂载
	const newOrb = !boxPick && !runnerPick && !assistantTarget;
	const linkedSel =
		linkedPick && linkedPick.projectId === projectId ? linkedPick.ids : null;
	const projectLinks = useProjectLinks(projectId ?? "", newOrb).data?.links;
	const linkable =
		newOrb && projectId ? (projectLinks ?? []).filter((l) => l.available) : [];
	const linkedChecked = effectiveLinkedSel(linkedSel, linkable);
	const toggleLinked = (linkedProjectId: string) => {
		if (projectId)
			patchHomeChoice({
				linked: {
					projectId,
					ids: toggleLinkedSel(linkedSel, linkable, linkedProjectId),
				},
			});
	};
	// 开场模式的命令本身不发给模型（全局助手的协调对话没有这些模式，原样发送）。
	const started = assistantTarget ? null : startModePrompt(prompt);
	const guided = started?.mode === "guided-goal";
	const assistantRef = useRef(assistantTarget);
	assistantRef.current = assistantTarget;
	// 用户切换过全局助手与普通对象之后，三个胶囊的收起 / 展开才播动画（偏好读到后的初始对象直接到位）
	const [pillsMotion, setPillsMotion] = useState(false);
	const choose = (next: Target) => {
		if ((next.kind === "assistant") !== assistantTarget) setPillsMotion(true);
		patchHomeChoice({ target: next });
	};
	const att = useDraftAttachments(HOME_COMPOSER, {
		library: assistantTarget,
		// 新加入的附件在光标处插入附件占位（`tok` 在下面创建，回调只在事件里调用）
		onAdd: (added) => tok.insertAttachments(added),
	});
	useEffect(() => claimComposer(HOME_COMPOSER), []);
	useDraftSync(HOME_COMPOSER, att.applyRestore);
	const missing = useMemo(
		() => missingAttachments(att.items, prompt, tokens),
		[att.items, prompt, tokens],
	);
	/** 因为有附件没加上而停下了一次发送 */
	const [blocked, setBlocked] = useState(false);
	const fileDrop = useFileDrop({
		enabled: true,
		onFiles: (files) => void att.addFiles(files),
	});
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<string | null>(null);
	/** 没发出去的原因和内容无关，接着打字时不收起 */
	const keepError = useRef(false);
	const fail = (text: string) => {
		keepError.current = true;
		setError(text);
	};
	const [conflict, setConflict] = useState<ProfileConflict | null>(null);
	const [conflictBusy, setConflictBusy] = useState<ConflictChoice | null>(null);
	const [conflictError, setConflictError] = useState<unknown>(null);
	const [dirConflict, setDirConflict] = useState<DirConflict | null>(null);
	const [dirBusy, setDirBusy] = useState<DirChoice | null>(null);
	const [dirError, setDirError] = useState<unknown>(null);
	// 撞上冲突的那次请求（冲突重试只在它上面加使用方式，不再按当前胶囊重新构造）
	const conflictReq = useRef<{
		body: Schemas["CreateThreadRequest"];
		text: string;
		draft: HomeDraft;
	} | null>(null);
	const ref = useRef<HTMLTextAreaElement>(null);
	const trayRef = useRef<HTMLDivElement>(null);
	const [caret, setCaret] = useState(0);
	const [expanded, toggleExpanded] = useExpandedInput(ref, setCaret);
	useGrowingInput(ref, prompt, expanded);
	useSentEdits(ref, () => getComposerDraft(HOME_COMPOSER).inFlight);
	useDraftUndo(HOME_COMPOSER, ref, {
		restore: att.restore,
		remove: att.remove,
		onCaret: setCaret,
	});
	const tok = useComposerTokens({
		get: () => getComposerDraft(HOME_COMPOSER),
		set: ({ text, tokens }) =>
			patchComposerDraft(HOME_COMPOSER, { text, tokens }),
		inputRef: ref,
		expanded,
		onCaret: setCaret,
		projectId: assistantTarget ? undefined : projectId,
		addFiles: (files) => void att.addFiles(files),
		removeAttachments: (keys) => {
			for (const k of keys) att.remove(k);
		},
	});
	const removeAttachment = (key: string) => {
		tok.dropAttachmentTokens([key]);
		att.remove(key);
	};
	const annotation = useImageAnnotation(HOME_COMPOSER, att, removeAttachment);
	// 附件条上的粘贴 / 密钥卡片：输入框里出现的占位
	const cards = useMemo(
		() => cardTokens(tokensInText(prompt, tokens)),
		[prompt, tokens],
	);
	// 常用语（M47）：首页新建输入框没有线程，只给常用语；空输入框时显示在托盘顶部，点一下填入不发送
	const homePhrases = useComposerSuggestions().data?.phrases;
	const phraseStrip =
		prompt === "" && homePhrases
			? stripItems({ phrases: homePhrases, habits: [] })
			: [];
	const pickPhrase = (text: string) => {
		setPrompt(text);
		setCaret(text.length);
		requestAnimationFrame(() => {
			const el = ref.current;
			if (!el) return;
			el.focus({ preventScroll: true });
			el.setSelectionRange(text.length, text.length);
		});
	};
	const refMenu = useRefMenu({
		projectId:
			!assistantTarget &&
			projects.data?.projects.find((p) => p.id === projectId)?.github?.bound
				? projectId
				: undefined,
		// 关联仓库（M53）：首屏当前会挂载的那些也取候选
		linkedProjectIds: linkedChecked,
		text: prompt,
		caret,
		tokens,
		repo: projects.data?.projects.find((p) => p.id === projectId)?.github
			?.fullName,
		insertToken: tok.insertToken,
	});
	// `@` 提及调色板：首页还没有线程，只有 Chat 与 Secrets 作用域（其它作用域提示进入线程后可用）；Chat 按将要新建的
	// 对话列候选：全局助手同其对话，工作线程同项目 + 新 orb 要挂的关联项目（box、runner 时 linkedChecked 为空）
	const mention = useMentionMenu({
		newThread: assistantTarget
			? { target: "assistant" }
			: { target: "work", projectId, linkedProjectIds: linkedChecked },
		projectId: assistantTarget ? undefined : projectId,
		text: prompt,
		caret,
		insertToken: tok.insertToken,
		replaceRange: tok.replaceRange,
		onCreateSecret: (name) => tok.openSecretDialog(name ? { name } : undefined),
		enabled: !prompt.startsWith("/"),
	});
	// `/` 命令菜单：开场模式 + 同项目最近线程上报的命令 + 控制面 omp 配置里的技能与文件命令（全局助手不列）
	const slashCommands = useSlashCommands(
		projectId ?? null,
		!assistantTarget && prompt.startsWith("/"),
	);
	const menuCommands = useMemo(
		() =>
			slashCommands.data?.commands.flatMap((c): RpcAvailableSlashCommand[] =>
				isCommandSource(c.source)
					? [
							{
								name: c.name,
								description: c.description,
								source: c.source,
								input: c.hint ? { hint: c.hint } : undefined,
								allowArgs: true,
							},
						]
					: [],
			) ?? null,
		[slashCommands.data],
	);
	const menu = useCommandMenu(
		null,
		assistantTarget ? "" : prompt,
		menuCommands,
		"new_thread",
	);
	const [menuActive, setMenuActive] = useState(0);
	const [menuDismissed, setMenuDismissed] = useState(false);
	const menuOpen = menu !== null && !menuDismissed;
	const menuEntries = menu?.entries ?? [];
	const pickCommand = (entry: MenuEntry) => {
		setPrompt(entry.submit ? entry.insert.trim() : entry.insert);
		setMenuDismissed(entry.submit);
		setMenuActive(0);
		ref.current?.focus();
	};
	// 首次出场：品牌标、标题、输入卡依次上移淡入（仅本次页面会话里第一次挂载）
	const [intro] = useState(() => !introPlayed);
	// 启动画面的大品牌标落到输入框上方的品牌标（lib/boot-splash.ts）；已交接过时无操作
	const markRef = useRef<HTMLSpanElement>(null);
	useLayoutEffect(() => releaseSplash(markRef.current), []);

	// 手机上点分区过来只是看列表，不弹键盘；停在这里再点「＋」，标记没了，照常聚焦
	const browsing = useLocation().state?.[BROWSE] === true;
	useEffect(() => {
		introPlayed = true;
		if (!browsing) ref.current?.focus();
	}, [browsing]);

	// 别处交给首屏的提示（Artifacts 空态磁贴、把评论发给新线程、系统分享选了「新线程」）：取走后写进输入框（与项目）并聚焦
	const homeSeed = useUi((s) => s.homeSeed);
	const addUploaded = att.addUploaded;
	useEffect(() => {
		if (!homeSeed) return;
		const seed = uiStore.getState().takeHomeSeed();
		if (!seed) return;
		// 项目、Box 入口可只带选择项；分享、待办等带来的文字接在现有草稿后面。
		const prev = getComposerDraft(HOME_COMPOSER).text;
		const text =
			prev && seed.text ? `${prev}\n\n${seed.text}` : prev || seed.text;
		if (text !== prev) patchComposerDraft(HOME_COMPOSER, { text });
		// 换了项目（或明确不选项目）：上次给别的项目选的执行位置不跟过来，按这个项目的默认
		if (
			seed.projectId !== undefined &&
			(seed.projectId ?? undefined) !== getHomeChoice().projectId
		)
			patchHomeChoice({
				projectId: seed.projectId ?? undefined,
				executor: { kind: "new_orb" },
				runner: null,
				box: null,
				profile: null,
			});
		setSeedTodo(
			seed.todoId && seed.projectId
				? {
						id: seed.todoId,
						projectId: seed.projectId,
						title: seed.text.split("\n")[0] ?? "",
					}
				: null,
		);
		setSeedSpace(seed.space ?? null);
		// box 页的「新线程」：立即预选（不等 box 列表——seed 取走即清空），对象切回工作线程（偏好是全局助手时也一样）
		if (seed.executor) {
			patchHomeChoice({
				box: {
					boxId: seed.executor.boxId,
					...(seed.executor.app ? { app: seed.executor.app } : {}),
				},
				runner: null,
			});
		}
		// 系统分享进来的附件是线程附件，项目、待办、Space 里也只能放工作线程：对象同样切回工作线程，已选的模型留着
		const { target: chosen } = getHomeChoice();
		if (
			(seed.executor || seed.attachments || seed.space || seed.projectId) &&
			(!chosen || chosen.kind === "assistant")
		)
			patchHomeChoice({ target: { kind: "role", role: "default" } });
		if (seed.attachments) addUploaded({ attachments: seed.attachments });
		requestAnimationFrame(() => {
			const el = ref.current;
			if (!el) return;
			el.focus();
			el.setSelectionRange(text.length, text.length);
		});
	}, [homeSeed, addUploaded]);

	useEffect(() => {
		const onKey = (e: KeyboardEvent) => {
			if (!(e.ctrlKey || e.metaKey)) return;
			const k = e.key.toLowerCase();
			const map: Record<string, Pill> = {
				m: "executor",
				j: "project",
				s: "role",
				b: "profile",
			};
			const p = map[k];
			if (!p) return;
			// 模态对话框（如新建项目）打开时胶囊快捷键不响应，免得在遮罩后面开弹层
			if (modalHosts().length > 0) return;
			// 全局助手：执行位置、项目、Profile 胶囊不在，它们的快捷键也不响应（Ctrl+B 照旧留给侧栏开关）
			if (p !== "role" && assistantRef.current) return;
			// Ctrl+B 只在输入框或弹层选项里切 Profile 弹层（且胶囊在时）；其余时候留给全局的侧栏开关
			const at = e.target;
			const here =
				inEditable(at) ||
				(at instanceof Element && at.matches("[data-option]"));
			if (p === "profile" && !(here && showProfileRef.current)) return;
			e.preventDefault();
			setPill((cur) => (cur === p ? null : p));
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, []);

	const profileList = profiles.data?.profiles ?? [];
	// Profile 胶囊：新 orb 且至少有一个 Profile 时出现（runner、box 用那台机器自己的浏览器）
	const showProfile = !runnerPick && !boxPick && profileList.length > 0;
	const showProfileRef = useRef(showProfile);
	showProfileRef.current = showProfile;
	const project = projects.data?.projects.find((p) => p.id === projectId);
	// 胶囊与弹层直接显示、选中实际生效的值；没动过时 profilePick / executor 仍是「跟随默认」（请求里不带字段），
	// 换项目后跟着新项目的默认走
	const defaultProfileId = project?.defaultBrowserProfileId ?? "";
	const shownProfile = profilePick ?? defaultProfileId;
	const shownProfileName = shownProfile
		? (profileList.find((p) => p.id === shownProfile)?.name ?? shownProfile)
		: t("newThread.profileNone");
	const profileText: PillText = {
		label: t("newThread.profileLabel", { name: shownProfileName }),
		main: shownProfileName,
	};
	/** 选回项目默认即恢复「跟随默认」，与没动过时的请求一致。 */
	const pickProfile = (id: string) => {
		patchHomeChoice({ profile: id === defaultProfileId ? null : id });
		setPill(null);
	};
	// 项目还没读到时不知道它的默认落点，先不显示一个可能不对的
	const projectPending = !!projectId && !project && projects.isPending;
	const newOrbDefault = projectPending
		? undefined
		: defaultNewOrb(providers.data, project);
	const shownNewOrb = executor.provider
		? { provider: executor.provider, type: executor.type }
		: newOrbDefault;
	// 胶囊的无障碍名保持原拼接字符串；视觉上把「·」后的部分拆成徽标
	const boxText = boxPick ? boxLabel(boxPick, boxes.data?.boxes, t) : null;
	const executorText: PillText = boxText
		? boxText.text
		: runnerPick
			? {
					// 「这台电脑」只显示目录；别的 runner 前面带上 runner 名
					label: `${runnerPick.local ? "" : `${runnerPick.runnerName} · `}${runnerPick.dir.path}${runnerPick.mode === "worktree" ? ` · ${t("runner.modeWorktree")}` : ""}`,
					main: `${runnerPick.local ? "" : `${runnerPick.runnerName} · `}${runnerBaseName(runnerPick.dir.path)}`,
					badge:
						runnerPick.mode === "worktree"
							? t("runner.worktreeBadge")
							: undefined,
				}
			: shownNewOrb
				? {
						label: `${shownNewOrb.provider}${shownNewOrb.type ? ` · ${shownNewOrb.type}` : ""}`,
						main: shownNewOrb.provider,
						badge: shownNewOrb.type,
					}
				: { label: t("newThread.newOrb"), main: t("newThread.newOrb") };
	// 上次选的项目、机器或 Profile 已经没有、离线或停用了：改回默认并说明，不卡住发送。只核对这次打开首页时带进来的那些，
	// 且等列表是新拉到的才下结论（刚建好的项目可能还不在旧列表里）
	const [restored] = useState(getHomeChoice);
	const [dropped, setDropped] = useState<string[]>([]);
	const runners = useRunners(restored.runner !== null);
	const gone = {
		project:
			!!projectId &&
			projectId === restored.projectId &&
			projects.isSuccess &&
			!projects.isFetching &&
			!project,
		executor:
			!!executor.provider &&
			executor === restored.executor &&
			providers.isSuccess &&
			!providers.isFetching &&
			!providers.data.providers.some(
				(p) =>
					p.name === executor.provider &&
					!p.disabledAt &&
					p.online &&
					p.orbTypes.some((o) => o.name === executor.type),
			),
		runner:
			runnerPick !== null &&
			runnerPick === restored.runner &&
			runners.isSuccess &&
			!runners.isFetching &&
			!runners.data.runners.some(
				(r) => r.id === runnerPick.runnerId && r.online,
			),
		box:
			boxPick !== null &&
			boxPick === restored.box &&
			boxes.isSuccess &&
			!boxes.isFetching &&
			boxLabel(boxPick, boxes.data.boxes, t).state === "gone",
		profile:
			!!profilePick &&
			profilePick === restored.profile &&
			profiles.isSuccess &&
			!profiles.isFetching &&
			!profileList.some((p) => p.id === profilePick),
	};
	const goneKey = (["project", "executor", "runner", "box", "profile"] as const)
		.filter((k) => gone[k])
		.join();
	useEffect(() => {
		if (!goneKey) return;
		const now = getHomeChoice();
		// 同一次提交里别处带来的新选择（种子）已经换掉的不再动
		const same = {
			project: now.projectId === restored.projectId,
			executor: now.executor === restored.executor,
			runner: now.runner === restored.runner,
			box: now.box === restored.box,
			profile: now.profile === restored.profile,
		};
		const keys = goneKey.split(",").filter((k) => same[k as keyof typeof same]);
		if (keys.length === 0) return;
		const names: string[] = [];
		if (keys.includes("project")) {
			names.push(t("newThread.gone.project"));
			patchHomeChoice({ projectId: undefined });
		}
		if (keys.includes("executor")) {
			if (!now.runner && !now.box) names.push(now.executor.provider ?? "");
			patchHomeChoice({ executor: { kind: "new_orb" } });
		}
		if (keys.includes("runner")) {
			names.push(now.runner?.runnerName ?? "");
			patchHomeChoice({ runner: null });
		}
		if (keys.includes("box")) {
			names.push(now.box?.app ?? "Box");
			patchHomeChoice({ box: null });
		}
		if (keys.includes("profile")) {
			names.push(t("newThread.profileTitle"));
			patchHomeChoice({ profile: null });
		}
		setDropped((d) => [...d, ...names]);
	}, [goneKey, restored, t]);
	const projectName = projectId
		? (project?.name ?? (projectPending ? "…" : projectId))
		: t("newThread.noProject");
	const projectText: PillText = { label: projectName, main: projectName };
	const roles = useRoleOptions();
	const catalog = useModelCatalog().data;
	// 普通 role 的托盘光晕与色场用该 role 的色相（与 Ctrl+P 轨道同色）；指定模型与全局助手由 CSS 各自取色
	const trayHue =
		target.kind === "role"
			? roles.find((r) => r.role === target.role)?.hue
			: undefined;
	// Ctrl+P 的轨道：cycleOrder 里的 role，与胶囊弹层同序同色；没配置模型的 role 跳过（与 omp 的 cycleRoleModels 一致）
	const railSlots = useMemo<RailSlot[]>(
		() =>
			roles
				.filter((r) => r.inCycle)
				.map((r) => ({
					id: r.role,
					label: r.name,
					hue: r.hue,
					avatar: { identity: r.identity, of: r.of, glyph: r.glyph },
					ok: r.role === "default" || !!r.selector,
					title: r.model
						? `${modelSelector(r.model)}${r.thinking ? `:${r.thinking}` : ""}`
						: (r.selector ??
							(r.role === "default"
								? t("newThread.defaultModel")
								: t("roles.unconfigured"))),
				})),
		[roles, t],
	);
	// default 不在 cycleOrder 时它只是某个 role 的别名就算作那个 role（与胶囊弹层的选中一致）
	const defaultOpt = roles.find((r) => r.role === "default");
	const railActive =
		target.kind !== "role"
			? undefined
			: target.role === "default" && defaultOpt && !defaultOpt.inCycle
				? defaultOpt.alias?.role
				: target.role;
	const [railFlash, setRailFlash] = useState(0);
	const [railNote, setRailNote] = useState<string | undefined>(undefined);
	/** 按方向换到下一个可用 role；当前对象不是轨道里的 role（全局助手、指定模型）时从头（或尾）开始。 */
	const cycleTarget = (dir: 1 | -1) => {
		setRailFlash((f) => f + 1);
		const usable = railSlots.flatMap((s, i) => (s.ok ? [i] : []));
		const at = usable.indexOf(railSlots.findIndex((s) => s.id === railActive));
		const next =
			at < 0
				? usable.at(dir === 1 ? 0 : -1)
				: usable.length < 2
					? undefined
					: usable[(at + dir + usable.length) % usable.length];
		const slot = next === undefined ? undefined : railSlots[next];
		if (!slot) {
			setRailNote(t("roles.onlyOne"));
			return;
		}
		setRailNote(undefined);
		choose({ kind: "role", role: slot.id });
	};
	useRegisterActions({
		roleNext: () => {
			if (!uiStore.getState().dialog) cycleTarget(1);
		},
		rolePrev: () => {
			if (!uiStore.getState().dialog) cycleTarget(-1);
		},
	});
	// 执行位置、项目、Profile 三个胶囊：hidden（不在 DOM 里）→ shown → leaving（FADE_MS 淡出后回到 hidden）
	const [pillsPhase, setPillsPhase] = useState<Phase>(
		assistantTarget ? "hidden" : "shown",
	);
	useLayoutEffect(() => {
		if (!assistantTarget) {
			setPillsPhase("shown");
			return;
		}
		if (!pillsMotion) {
			setPillsPhase("hidden");
			return;
		}
		setPillsPhase((p) => (p === "hidden" ? p : "leaving"));
		const id = window.setTimeout(() => setPillsPhase("hidden"), FADE_MS);
		return () => window.clearTimeout(id);
	}, [assistantTarget, pillsMotion]);
	// 切到助手的那一帧就开始淡出（不等 effect 把状态改成 leaving）；展开时新挂载的胶囊组播进场
	const pillsAnim =
		pillsPhase === "leaving" || assistantTarget
			? "home-pills-out"
			: pillsMotion
				? "home-pills-in"
				: "";
	// 托盘里是玻璃（backdrop-filter）：opacity < 1 的祖先会截断模糊，淡入那 420ms 里托盘先透明再突然变磨砂，所以托盘只位移不淡入
	const rise = (delay: string, fade = true) =>
		intro
			? `transition-[opacity,translate] duration-300 ease-out starting:translate-y-2 ${fade ? "starting:opacity-0" : ""} ${delay}`
			: "";

	const ime = useImeComposition();
	/** 正在选词的那一段（还没上屏的拼音）在正文里的位置 */
	const spelling = useRef({ start: 0, length: 0 });
	/** 去掉还没上屏的拼音，返回它原来的位置；没在选词就什么都不做。`end` 会让浏览器把拼音上屏的，在它之后去掉。 */
	const cutSpelling = (end?: () => void): number | undefined => {
		const composing = ime.isComposing();
		const { start, length } = spelling.current;
		end?.();
		if (!composing) return undefined;
		const { text } = getComposerDraft(HOME_COMPOSER);
		patchComposerDraft(HOME_COMPOSER, {
			text: text.slice(0, start) + text.slice(start + length),
		});
		return start;
	};
	/** 触屏：发送即收起软键盘 */
	const hideKeyboard = () => {
		if (window.matchMedia?.("(pointer: coarse)").matches)
			cutSpelling(() => ref.current?.blur());
	};

	/**
	 * 同步在途标志（不等 `busy` 重渲染）：一次创建从进入到结束——含等 Box 列表、成功后到导航前的变形动画——
	 * 期间再按 Enter、点发送、冲突对话框重发都不再发起。`run` 返回 true 表示已交给导航，由导航那一刻放开。
	 */
	const sending = useRef(false);
	/** 已经建好、正在跳过去：离开首页那一刻才带走接着写的，跳转途中打的字也不落下。 */
	const handOver = useRef<(() => void) | null>(null);
	const here = useRef(false);
	const { key: place } = useLocation();
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了页面就算离开
	useLayoutEffect(() => {
		here.current = true;
		return () => {
			here.current = false;
			handOver.current?.();
		};
	}, [place]);
	const exclusive = async (run: () => Promise<boolean>) => {
		if (sending.current || handOver.current) return;
		sending.current = true;
		let handedOff = false;
		try {
			handedOff = await run();
		} finally {
			if (!handedOff) sending.current = false;
		}
	};

	// 断网时按了发送：等连上再发，那时按输入框里的内容发，之前可以取消。请求还没有发出去，不会新建两条
	const online = useConnection((s) => s.status === "open");
	const [waitingOnline, setWaitingOnline] = useState(false);
	// 正在编辑图片时等编辑完：换上副本之前发出去的还是原图
	const ready = online && !annotation.editor;
	useEffect(() => {
		if (!waitingOnline || !ready) return;
		setWaitingOnline(false);
		void submitRef.current();
	}, [waitingOnline, ready]);
	const waitingRef = useRef(waitingOnline);
	waitingRef.current = waitingOnline;
	useEffect(
		() => () => {
			if (waitingRef.current) showToast({ text: t("newThread.offlineLeft") });
		},
		[t],
	);

	/** 发送当前输入：全局助手新建助手对话；其余新建线程，Profile 被占用时记下这次请求并弹冲突对话框。 */
	const submit = async (): Promise<unknown> => {
		setDropped([]);
		// 密钥还在等回答（粘贴的内容还没落进草稿）：不发送，焦点交给询问面板
		if (tok.pending) {
			tok.focusPrompt();
			return;
		}
		// 不可发送的登记或恢复没存上之前不发送；存好后按那时的附件重新提交（见 `state/withheld.ts`）
		const saving = settleWithheld(HOME_COMPOSER);
		if (saving) {
			let saved = false;
			await exclusive(async () => {
				try {
					await saving;
					saved = true;
				} catch (e) {
					fail(describeError(e, t));
				}
				return false;
			});
			if (!saved) return;
			flushSync(() => undefined);
			return submitRef.current();
		}
		if (isReconnecting()) {
			setError(null);
			if (guided || prompt.trim() || att.hasFiles) setWaitingOnline(true);
			return;
		}
		let held: HomeSend | undefined;
		return exclusive(async () => {
			setBlocked(false);
			keepError.current = false;
			// 占位展开成发给 agent 的文本（附件按这一批编号）
			const text = expandTokens(
				started ? started.prompt : prompt.trim(),
				tokens,
				attachmentRefs(att.items),
			);
			if (!guided && !text && !att.hasFiles) return false;
			// 转录里认回占位时用输入框里的标签与编号（Core 的 richText 没带时）
			rememberSentTokens(tokens);
			// 目标、引导访谈和循环由 Core 自行提交首轮，不接收附件；访谈可以从空白开始。
			if (started && TEXT_ONLY_START_MODES[started.mode] && att.hasFiles) {
				setError(t("newThread.textOnlyStart", { name: started.mode }));
				return false;
			}
			if (att.uploading) {
				setError(t("attachments.waitUpload"));
				return false;
			}
			if (missing.names.length > 0) {
				setBlocked(true);
				return false;
			}
			// 其余斜杠命令：Oryn 不让用的报原因；客户端接管的（/compact、/model…）都作用于已有会话，开线程之后再用；
			// 交给 omp 的（技能、自定义 / 文件命令…）照原文作为首条提示词
			const slash =
				started || target.kind === "assistant" ? null : parseSlash(prompt);
			const action = slash && resolveSlash(slash, NEW_THREAD_SLASH_CONTEXT);
			if (action?.kind === "unavailable") {
				setError(
					t(`slash.unavailable.${action.reason}`, { name: action.name }),
				);
				return false;
			}
			if (slash && action && action.kind !== "prompt") {
				setError(t("newThread.threadOnlyCommand", { name: slash.name }));
				return false;
			}
			held = holdHomeSend();
			if (held)
				held.typing = () =>
					ref.current !== null && document.activeElement === ref.current;
			// 切走再回来时上一次可能还没有结果：同一份不发第二遍
			if (!held) {
				fail(t("composer.sync.changed"));
				return false;
			}
			const draft: HomeDraft = {
				sent: held,
				left: att.items.filter((i) => i.withheld),
			};
			if (!modelGate.known() && (await modelGate.stillLacks())) {
				fail(t("setup.needModel"));
				return false;
			}
			if (target.kind === "assistant") {
				await sendAssistant(text, target, draft);
				return false;
			}
			if (
				!boxPick &&
				!runnerPick &&
				providers.data &&
				!hasOrbProvider(providers.data.providers)
			) {
				// 可能刚在别处接好：重新读一次再下结论，这次没读到就不拦
				const [nodes, machines] = await Promise.all([
					providers.refetch(),
					ownMachines.refetch(),
				]);
				if (nodes.isSuccess && !hasOrbProvider(nodes.data.providers)) {
					// 接了自己的电脑、没有能新建环境的节点：让主人选那台电脑
					const none =
						machines.data !== undefined && !hasRunner(machines.data.runners);
					if (!none) setPill("executor");
					fail(t(none ? "setup.needMachine" : "setup.pickMachine"));
					return false;
				}
			}
			if (boxPick) {
				// box 列表还在加载时等它；选中的 box / app 现在不能开线程就不发请求，打开执行位置弹层说明
				const list = boxes.data?.boxes ?? (await boxes.refetch()).data?.boxes;
				if (boxLabel(boxPick, list, t).state !== "ok") {
					setPill("executor");
					fail(t("boxes.picker.gone"));
					return false;
				}
			}
			if (runnerPick && runnerPickInvalid(runnerPick)) {
				setPill("executor");
				setError(t("runner.worktreeNameInvalid"));
				return false;
			}
			const checker =
				review.on && !boxPick && !runnerPick
					? resolveChecker(
							review,
							reviewDoer(target, roles),
							roles,
							catalogPickerModels(catalog),
						)
					: undefined;
			return send(
				{
					prompt: text,
					executor: boxPick
						? {
								kind: "box",
								boxId: boxPick.boxId,
								...(boxPick.app ? { app: boxPick.app } : {}),
							}
						: runnerPick
							? runnerExecutor(runnerPick, text)
							: executor,
					...(projectId ? { projectId } : {}),
					...(linkedTodo ? { todoId: linkedTodo.id } : {}),
					...(seedSpace ? { spaceId: seedSpace.id } : {}),
					...(projectId
						? linkedProjectsField(linkedSel, projectLinks, newOrb)
						: {}),
					...(att.contents.length > 0 ? { images: att.contents } : {}),
					...(att.attachmentIds.length > 0
						? { attachments: att.attachmentIds }
						: {}),
					...(started ? { startMode: started.mode } : {}),
					...(target.kind === "role"
						? { role: target.role }
						: {
								model: {
									provider: target.model.provider,
									id: target.model.id,
								},
							}),
					...(target.thinking ? { thinkingLevel: target.thinking } : {}),
					...(checker
						? { review: { enabled: true, ...reviewBody(review, checker) } }
						: {}),
					...(!runnerPick && !boxPick && profilePick !== null
						? { browserProfileId: profilePick }
						: {}),
				},
				text,
				draft,
			);
		}).finally(() => held && releaseHomeSend(held));
	};

	const submitRef = useRef(submit);
	submitRef.current = submit;
	/** 从放大编辑层发出时先回到托盘：错误、密钥询问与发送动画都在那里 */
	const sendNow = () => {
		// 密钥询问还没答完：先别换挂载点，填到一半的名字和范围会丢
		if (expanded && !tok.pending) toggleExpanded(false);
		void submit();
	};

	/** 去掉没加上的附件与找不到文件的占位，其余照发。 */
	const sendWithoutMissing = () => {
		tok.dropAttachmentTokens(missing.keys);
		for (const key of missing.keys) att.remove(key);
		clearDraftHistory(HOME_COMPOSER);
		flushSync(() => undefined);
		void submitRef.current();
	};

	/** 等新建的结果时接着写的，带进新线程的输入框；还有附件在传的留在首页，传完仍能发。 */
	const carryOver = (
		threadId: string,
		left: readonly AttachmentItem[],
		caret: number,
	) => {
		const { text, tokens, attachments } = getComposerDraft(HOME_COMPOSER);
		const stay = new Set(left.map((i) => i.key));
		const added = attachments.filter((a) => !stay.has(a.key));
		// 焦点和光标也交过去，跳转动画期间打的字直接进新线程的输入框
		if (ref.current && document.activeElement === ref.current)
			patchComposerDraft(threadId, {
				selection: { start: caret, end: caret, focused: true },
			});
		if (!text.trim() && added.length === 0) return;
		if (added.some((a) => !a.attachment && !a.libraryFile && !a.image)) return;
		patchComposerDraft(threadId, { text, tokens, attachments: added });
		att.detach(added.map((a) => a.key));
		patchComposerDraft(HOME_COMPOSER, { text: "", tokens: [] });
		clearDraftHistory(HOME_COMPOSER);
	};

	/** 用这一版首页草稿新建；没有随它发出的附件留在首页，并说明是哪几张。 */
	const createFromDraft = async <T extends { id: string }>(
		{ sent, left }: HomeDraft,
		create: Parameters<typeof createFromHomeDraft<T>>[1],
	): Promise<T> => {
		const made = await createFromHomeDraft(
			sent,
			create,
			syncedAttachments(left),
		);
		const finish = () => {
			handOver.current = null;
			window.removeEventListener("popstate", finish);
			const typed = () => getComposerDraft(HOME_COMPOSER).text;
			let caret = cutSpelling() ?? ref.current?.selectionStart ?? 0;
			const before = typed().length;
			// 附件从实际列表里直接摘掉，不给要离开的首页排队：下次打开时那份已经过时
			const stay = new Set(left.map((i) => i.key));
			att.detach(sent.marker.keys.filter((key) => !stay.has(key)));
			dropHomeSent(sent, syncedAttachments(left), true);
			// 发出的那份在最前面，去掉多少光标就往前挪多少
			caret = Math.max(0, caret - (before - typed().length));
			carryOver(made.id, left, caret);
			endHomeHandOver();
		};
		handOver.current = finish;
		// 新页面还没出来就按了返回：首页一直没卸载，也算交接完
		window.addEventListener("popstate", finish);
		if (!here.current) finish();
		if (left.length > 0)
			showToast({
				text: t("attachments.notSentHome", {
					names: left.map((i) => i.name).join(t("attachments.nameSep")),
				}),
			});
		return made;
	};

	/** 全局助手：新建助手对话，首条消息、库文件、图片、所选模型与思考档位都带上，然后跳过去。 */
	const sendAssistant = async (
		text: string,
		to: Extract<Target, { kind: "assistant" }>,
		draft: HomeDraft,
	) => {
		setBusy(true);
		setError(null);
		try {
			const thread = await createFromDraft(draft, (homeDraft) =>
				createAssistantConversation({
					homeDraft,
					...(text ? { prompt: text } : {}),
					...(att.fileIds.length > 0 ? { files: att.fileIds } : {}),
					...(att.contents.length > 0 ? { images: att.contents } : {}),
					...(to.model
						? { model: { provider: to.model.provider, id: to.model.id } }
						: {}),
					...(to.thinking ? { thinkingLevel: to.thinking } : {}),
				}),
			);
			// 助手的 agent 可能还在启动：转录先以「发送中」气泡显示首条消息，第一条 user 条目入库即清除
			addPendingPrompt(thread.id, text);
			hideKeyboard();
			keepHomePlace();
			navigate(`/assistant/${thread.id}`);
		} catch (e) {
			fail(describeError(e, t));
		} finally {
			setBusy(false);
		}
	};

	/**
	 * 冲突对话框里选了使用方式：重发撞上冲突的那次请求，并钉住对话框展示的 Profile。
	 * 「跟随项目默认」的请求不带 id，若照旧重发，服务端会按当时的项目默认重新解析；
	 * 期间默认被另一台设备改掉的话，接管的就成了用户没看到的另一个 Profile。
	 */
	const resolveConflict = (mode: ConflictChoice) => {
		const req = conflictReq.current;
		if (!conflict || !req) return;
		void exclusive(() =>
			send(
				{
					...req.body,
					browserProfileId: conflict.profileId,
					profileMode: mode,
				},
				req.text,
				req.draft,
				mode,
			),
		);
	};

	/**
	 * 目录冲突对话框里选了做法：在撞上冲突的那次请求上改执行位置后重发——
	 * 「新建 worktree」取提示词的 slug 作名字（冲突只出现在「当前目录」模式，没有填过名字），「仍然共用」带 `shareDir`。
	 */
	const resolveDirConflict = (choice: DirChoice) => {
		const req = conflictReq.current;
		if (req?.body.executor.kind !== "runner") return;
		const { worktree: _, shareDir: __, ...base } = req.body.executor;
		const name = worktreeSlug(req.text);
		void exclusive(() =>
			send(
				{
					...req.body,
					executor:
						choice === "worktree"
							? { ...base, worktree: { name } }
							: { ...base, shareDir: true },
				},
				req.text,
				req.draft,
				undefined,
				choice,
			),
		);
	};

	/** 新建线程；成功时返回 true（已交给导航，`sending` 在导航那一刻放开）。 */
	const send = async (
		body: Schemas["CreateThreadRequest"],
		text: string,
		draft: HomeDraft,
		mode?: ConflictChoice,
		dirChoice?: DirChoice,
	): Promise<boolean> => {
		setBusy(true);
		setError(null);
		if (mode) {
			setConflictBusy(mode);
			setConflictError(null);
		}
		if (dirChoice) {
			setDirBusy(dirChoice);
			setDirError(null);
		}
		try {
			const thread = await createFromDraft(draft, (homeDraft) =>
				createThread({ ...body, homeDraft }),
			);
			setConflict(null);
			setDirConflict(null);
			conflictReq.current = null;
			addPendingPrompt(
				thread.id,
				text,
				0,
				body.startMode === "guided-goal" ? "guided-goal" : undefined,
			);
			// 触屏：发送即收起软键盘，线程页也不再抢焦点（否则键盘会先收后弹闪一下）
			hideKeyboard();
			morphToThread(trayRef.current, () => {
				setSeedTodo(null);
				setSeedSpace(null);
				keepHomePlace();
				navigate(`/t/${thread.id}`);
				sending.current = false;
			});
			return true;
		} catch (e) {
			const c = profileConflictOf(e);
			// 冲突的目录正是声明的 git 仓库根时才能在旁边新建 worktree（子目录不行）
			const d =
				body.executor.kind === "runner"
					? dirConflictOf(
							e,
							body.executor.dir,
							Boolean(
								runnerPick?.dir.git &&
									runnerPick.dir.path === body.executor.dir,
							),
						)
					: null;
			if (mode) setConflictError(e);
			else if (dirChoice) setDirError(e);
			else if (c) {
				conflictReq.current = { body, text, draft };
				setConflict(c);
			} else if (d) {
				conflictReq.current = { body, text, draft };
				setDirConflict(d);
			} else fail(describeError(e, t));
			return false;
		} finally {
			setBusy(false);
			setConflictBusy(null);
			setDirBusy(null);
		}
	};

	const inputPad = "px-5 pt-4 pb-1.5 text-[14px] leading-5";
	// 补全菜单与密钥询问：相对托盘（或放大编辑层的底栏）向上弹出
	const popovers = (
		<>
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
			{menuOpen && (
				<CommandMenu
					entries={menuEntries}
					usage={menu.usage}
					active={menuActive}
					onPick={pickCommand}
				/>
			)}
		</>
	);
	const inputBlock = (
		<div
			className={
				expanded ? "relative flex min-h-0 flex-1 flex-col" : "relative"
			}
		>
			<RefHighlight text={prompt} inputRef={ref} className={inputPad} />
			<TokenHighlight
				text={prompt}
				tokens={tokens}
				inputRef={ref}
				className={inputPad}
			/>
			<textarea
				ref={ref}
				rows={4}
				value={prompt}
				data-draft-kept=""
				aria-label={t("newThread.prompt")}
				placeholder={t("newThread.placeholder")}
				// 托盘是 36px 大圆角：文字离边 20px，才不显得贴着弧线
				className={`relative block w-full resize-none bg-transparent ${expanded ? "min-h-0 flex-1" : "max-h-[40vh]"} ${inputPad} outline-none placeholder:text-faint focus-visible:outline-none ${MIRRORED_INPUT}`}
				onChange={(e) => {
					const next = e.target.value;
					// 红字说的是改之前的内容，改了就不再成立
					if (!keepError.current) setError(null);
					// 编辑让某附件的最后一个占位消失时一并移除附件
					tok.onEdit(next, (e.nativeEvent as InputEvent).isComposing);
					// 开始输入首字符时预取目标对话页分块，提交创建线程时零分块等待
					if (next.length > 0) {
						if (assistantTarget) preloadRouteForPath("/assistant");
						else preloadThreadPage();
					}
					setMenuActive(0);
					setMenuDismissed(false);
					setCaret(e.target.selectionStart);
				}}
				onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
				onKeyUp={(e) => setCaret(e.currentTarget.selectionStart)}
				onPaste={(e) => {
					const files = [...e.clipboardData.files];
					if (files.length > 0) {
						e.preventDefault();
						void att.addFiles(files);
						return;
					}
					tok.onPaste(e);
				}}
				onCompositionStart={(e) => {
					spelling.current = {
						start: e.currentTarget.selectionStart,
						length: 0,
					};
					ime.onCompositionStart();
				}}
				onCompositionUpdate={(e) => {
					spelling.current.length = e.data.length;
				}}
				onCompositionEnd={ime.onCompositionEnd}
				onBlur={ime.onBlur}
				onKeyDown={(e) => {
					if (ime.shouldIgnoreKeyDown(e)) return;
					if (mention.onKeyDown(e)) return;
					if (tok.onKeyDown(e)) return;
					if (refMenu.onKeyDown(e)) return;
					if (menuOpen && menuEntries.length > 0) {
						const entry = menuEntries[menuActive];
						if (e.key === "ArrowDown" || e.key === "ArrowUp") {
							e.preventDefault();
							const step = e.key === "ArrowDown" ? 1 : -1;
							setMenuActive(
								(a) => (a + step + menuEntries.length) % menuEntries.length,
							);
							return;
						}
						// Tab 总是补全；Enter 在输入还不是这一项时补全，已是这一项时照常发送
						if (
							entry &&
							(e.key === "Tab" ||
								(e.key === "Enter" &&
									!e.shiftKey &&
									prompt.trim() !== entry.insert.trim()))
						) {
							e.preventDefault();
							pickCommand(entry);
							return;
						}
					}
					if (e.key === "Escape" && (menuOpen || expanded)) {
						e.preventDefault();
						if (menuOpen) setMenuDismissed(true);
						else toggleExpanded(false);
						return;
					}
					// 与线程页同一套按键：发送键设成 ⌘/Ctrl+Enter 时回车只换行
					if (composerKeyAction(e, false, null, 0).action === "prompt") {
						e.preventDefault();
						sendNow();
					}
				}}
			/>
		</div>
	);
	const sendKey = (
		<button
			type="button"
			title={t("newThread.start")}
			aria-label={t("composer.send")}
			disabled={
				busy ||
				att.uploading ||
				tok.pending ||
				(!guided &&
					!(started ? started.prompt : prompt.trim()) &&
					!att.hasFiles)
			}
			onClick={sendNow}
			// 与线程页发送钮相同：强调色实心圆角方块，空态只降不透明度
			className="ml-1.5 inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-accent text-accent-fg shadow-xs transition-[scale,filter,opacity] duration-150 ease-out hover:brightness-110 active:scale-95 disabled:pointer-events-none disabled:opacity-45 disabled:shadow-none"
		>
			{busy ? (
				<Spinner size={14} />
			) : (
				<Icon name="send" size={16} weight="bold" />
			)}
		</button>
	);

	return (
		<Sheet inset={bp === "expanded"} className="flex h-full flex-col">
			{nativeOk && (
				// 原生页头的调色板：读这几个元素的计算颜色（useHeaderTheme，挂载时就要在）
				<span ref={probeRef} hidden>
					<i data-k="accent" className="text-accent-ink" />
					<i data-k="brand" style={{ color: "var(--brand)" }} />
					<i data-k="err" className="text-err" />
					<i data-k="warn" className="text-warn" />
					<i data-k="good" style={{ color: "var(--good)" }} />
					<i data-k="frost" style={{ color: "var(--frost)" }} />
				</span>
			)}
			{header && (
				// 原生接管时与线程页头同一几何（行高 46、下边距 8，没有安全区时上边距也是 8）：两页之间原生钮不跳
				<header
					ref={headRef}
					data-window-drag=""
					className={
						nativeLead
							? `flex shrink-0 items-center gap-1.5 px-3 pb-2 ${safeTop > 0 ? "h-[54px]" : "h-[62px] pt-2"}`
							: "flex h-12 shrink-0 items-center gap-1.5 px-2"
					}
				>
					<ChromeLead />
					{nativeLead ? (
						<button
							ref={leadRef}
							type="button"
							data-native-slot="lead"
							aria-label={t("nav.sidebar")}
							title={t("nav.sidebar")}
							aria-hidden={native || undefined}
							tabIndex={native ? -1 : undefined}
							className={native ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
							data-sidebar-toggle=""
							onClick={() => uiStore.getState().toggleSidebar()}
						>
							<Icon name="sidebar" size={19} />
						</button>
					) : (
						sidebarToggle && (
							<span className="relative inline-flex">
								<IconButton
									icon={bp === "expanded" ? "sidebar" : "menu"}
									label={
										compact && you > 0
											? t("attention.home.menu", { count: you })
											: t("nav.sidebar")
									}
									data-sidebar-toggle=""
									onClick={() => uiStore.getState().toggleSidebar()}
								/>
								{compact && you > 0 && (
									<span
										aria-hidden
										data-menu-dot=""
										className="pointer-events-none absolute top-1.5 right-1.5 h-2 w-2 rounded-full bg-accent ring-2 ring-[var(--panel)]"
									/>
								)}
							</span>
						)
					)}
					<span className="min-w-0 flex-1" />
					<ChromeTail />
				</header>
			)}
			{/* relative：托盘地平线（点阵与两侧的线）横向以这里为包含块铺满；isolate：它们的 z-index -1 只压在这层内容之下 */}
			<div
				className="relative isolate flex flex-1 items-start justify-center overflow-y-auto overflow-x-hidden px-3 pt-[10vh] pb-keyboard sm:items-center sm:pt-0"
				{...fileDrop.bind}
			>
				<FileDropOverlay active={fileDrop.dragging} />
				<div className="w-full max-w-2xl">
					<div className={`mb-3 flex justify-center ${rise("")}`}>
						<BrandMark ref={markRef} size={32} blink />
					</div>
					<HomeHeading
						target={target}
						roles={roles}
						project={projectId ? projectName : undefined}
						className={`mb-5 text-balance text-center font-semibold text-fg text-xl tracking-tight ${rise("delay-[60ms]")}`}
					/>
					{/*
					 * 舞台：单格 grid，托盘与地平线锚点叠在同一格，锚点纵向居中（零高）。按对象换色（R15）：全局助手是助手色相，
					 * 普通 role 是该 role 的色相；全局助手的点阵呼吸、线上流光，普通对象静止——没有包住托盘的描边特效。
					 */}
					<div
						className="home-stage grid"
						data-target={target.kind}
						style={
							trayHue ? ({ "--role-h": trayHue } as CSSProperties) : undefined
						}
					>
						<div
							aria-hidden
							className="home-horizon col-start-1 row-start-1 self-center"
							data-intro={intro || undefined}
						>
							<div className="home-dots" />
							<div className="home-line home-line-l" />
							<div className="home-line home-line-r" />
						</div>
						{/* 与线程页输入坞同一块 D 稿托盘：同一材质（glass-dock）、同样的分行；首页大一档圆角（18px） */}
						<div
							className={`home-tray relative isolate col-start-1 min-w-0 row-start-1 ${rise("delay-[120ms]", false)}`}
						>
							{/* 托盘背后的光场：玻璃底下有东西可模糊，居中态也看得出是玻璃；色相随舞台的对象 */}
							<div aria-hidden className="home-field" />
							<RoleRail
								slots={railSlots}
								activeId={railActive}
								flash={railFlash}
								anchorRef={trayRef}
								message={
									railNote ? { tone: "info", text: railNote } : undefined
								}
								onPick={(id) => {
									setRailFlash((f) => f + 1);
									choose({ kind: "role", role: id });
								}}
							/>
							{!expanded && popovers}
							<div ref={trayRef} className="glass glass-dock rounded-2xl">
								{/* 密钥询问停靠在输入框上方（不弹窗） */}
								{!expanded && tok.dialogs}
								<ComposerConflicts threadId={HOME_COMPOSER} inputRef={ref} />
								{(att.items.length > 0 ||
									cards.length > 0 ||
									annotation.editor) && (
									<Suspense
										fallback={
											<ul className="flex flex-wrap gap-2 px-3 pt-3">
												{att.items.map((it) => (
													<li
														key={it.key}
														className="rounded-lg border border-border bg-panel px-2.5 py-1 text-fg text-xs"
													>
														{it.name}
													</li>
												))}
											</ul>
										}
									>
										<LazyAttachmentStrip
											items={att.items}
											kept
											onRemove={removeAttachment}
											onRetry={att.retry}
											// 正在创建时这批附件已经随请求发出，换不了
											onAnnotate={busy ? undefined : annotation.open}
											editor={annotation.editor}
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
									</Suspense>
								)}
								<RedactedHistoryNotes
									threadId={HOME_COMPOSER}
									items={att.items}
								/>
								{started && (
									<div
										data-testid="home-start-mode-chip"
										className="flex items-center gap-2 px-5 pt-3 text-muted text-xs"
									>
										<Icon
											name={commandIcon(started.mode)}
											size={14}
											aria-hidden
											className="shrink-0 text-faint"
										/>
										<span className="min-w-0 truncate">
											{t(`newThread.startMode.${started.mode}`)}
										</span>
									</div>
								)}
								{linkedTodo && (
									<div
										data-testid="home-todo-chip"
										className="flex items-center gap-2 px-5 pt-3 text-muted text-xs"
									>
										<Icon
											name="list"
											size={14}
											aria-hidden
											className="shrink-0 text-faint"
										/>
										<span className="shrink-0 text-faint">
											{t("projectTodos.fromTodo")}
										</span>
										<span className="min-w-0 truncate">{linkedTodo.title}</span>
										<IconButton
											icon="close"
											box="sm"
											size={12}
											label={t("projectTodos.detach")}
											onClick={() => setSeedTodo(null)}
										/>
									</div>
								)}
								{seedSpace && !assistantTarget && (
									<div
										data-testid="home-space-chip"
										className="flex items-center gap-2 px-5 pt-3 text-muted text-xs"
									>
										<span className="shrink-0 text-faint">
											{t("space.joinSpace")}
										</span>
										<ProjectBadge
											name={seedSpace.name}
											icon={seedSpace.icon}
											size={14}
										/>
										<span className="min-w-0 truncate">{seedSpace.name}</span>
										<IconButton
											icon="close"
											box="sm"
											size={12}
											label={t("space.detachNew")}
											onClick={() => setSeedSpace(null)}
										/>
									</div>
								)}
								{linkedChecked.length > 0 && (
									<div
										data-testid="home-linked-chip"
										className="flex items-center gap-2 px-5 pt-3 text-muted text-xs"
									>
										<Icon
											name="link"
											size={14}
											aria-hidden
											className="shrink-0 text-faint"
										/>
										<button
											type="button"
											className="shrink-0 text-faint hover:text-muted"
											onClick={() => setPill("project")}
										>
											{t("linkedRepos.pick")}
										</button>
										<span className="flex min-w-0 flex-wrap gap-1">
											{linkable
												.filter((l) =>
													linkedChecked.includes(l.linkedProjectId),
												)
												.map((l) => (
													<Badge key={l.linkedProjectId}>
														<span className="font-mono">{l.mountName}</span>
													</Badge>
												))}
										</span>
									</div>
								)}
								<SuggestionStrip
									items={phraseStrip}
									onPick={(it) => pickPhrase(it.text)}
									inputRef={ref}
								/>
								{expanded ? (
									<ExpandedEditor
										onCollapse={() => toggleExpanded(false)}
										footer={
											<>
												{popovers}
												{tok.dialogs}
												{sendKey}
											</>
										}
									>
										{inputBlock}
									</ExpandedEditor>
								) : (
									inputBlock
								)}
								{/*
								 * 工具行。宽屏一行：附件 + 分隔、选项胶囊（对象在最前，其余三个在选全局助手时收起）、放大、发送钮。
								 * 窄屏两行：附件、放大与发送钮在第一行；分隔线下选项单独占第二行，都带名字，放不下时横向滚动。
								 */}
								<div
									className={`relative flex px-3 pb-3 ${compact ? "flex-wrap items-center gap-y-2" : "items-start gap-0.5"}`}
								>
									<div className="flex h-8 shrink-0 items-center">
										<AttachButton
											onFiles={(files) => void att.addFiles(files)}
											onInsertSecret={() => tok.openSecretDialog()}
										/>
										{!compact && (
											<span
												aria-hidden
												className="mx-1.5 h-[18px] w-px shrink-0 bg-[var(--glass-line)]"
											/>
										)}
									</div>
									<div
										className={
											compact
												? "-mx-3 order-last w-[calc(100%+1.5rem)] border-[var(--glass-line)] border-t px-3 pt-2"
												: "min-w-0 flex-1"
										}
									>
										<div
											// 滚动区上下各让 2px，模型图标右下角的思考级别角标才不被裁掉
											className={`flex min-h-8 min-w-0 items-center gap-1.5 ${compact ? "-mb-0.5 focus-inset overflow-x-auto overscroll-x-contain py-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden" : ""}`}
										>
											<RoleCapsule
												value={target}
												onChange={choose}
												allowAssistant
												review={boxPick || runnerPick ? undefined : review}
												onReviewChange={(next) =>
													patchHomeChoice({ review: next })
												}
												open={pill === "role"}
												onOpenChange={(open) => setPill(open ? "role" : null)}
												shape={compact ? "short" : "pill"}
												shortcut="Ctrl+S"
											/>
											{pillsPhase !== "hidden" && (
												<div
													data-testid="home-pills"
													className={`flex items-center gap-1.5 ${compact ? "grow" : "min-w-0"} ${pillsAnim}`}
												>
													<PillButton
														icon={
															boxPick
																? "hardDrives"
																: runnerPick
																	? "laptop"
																	: "box"
														}
														text={executorText}
														ref={executorRef}
														shortcut="Ctrl+M"
														active={pill === "executor"}
														onClick={() =>
															setPill(pill === "executor" ? null : "executor")
														}
														shape={compact ? "short" : "pill"}
													/>
													{showProfile && (
														<PillButton
															icon="browser"
															text={profileText}
															ref={profileRef}
															shortcut="Ctrl+B"
															active={pill === "profile"}
															onClick={() =>
																setPill(pill === "profile" ? null : "profile")
															}
															shape={compact ? "circle" : "pill"}
														/>
													)}
													<PillButton
														icon="folder"
														text={projectText}
														ref={projectRef}
														shortcut="Ctrl+J"
														active={pill === "project"}
														onClick={() =>
															setPill(pill === "project" ? null : "project")
														}
														shape={compact ? "short" : "pill"}
													/>
												</div>
											)}
										</div>
									</div>
									<div className="ml-auto flex h-8 shrink-0 items-center">
										<IconButton
											icon="maximize"
											label={t("composerExpand.open")}
											onClick={() => toggleExpanded(true)}
										/>
										{sendKey}
									</div>
									{pill === "executor" && !assistantTarget && (
										<Popover
											anchor={executorRef}
											onClose={() => setPill(null)}
											bodyTestId="executor-options-body"
										>
											<PopoverLabel>{t("newThread.newOrb")}</PopoverLabel>
											{(providers.data?.providers ?? [])
												.filter((p) => p.name !== "@host")
												.map((p) =>
													p.orbTypes.map((ot) => (
														<Option
															key={`${p.id}-${ot.name}`}
															selected={
																!runnerPick &&
																!boxPick &&
																shownNewOrb?.provider === p.name &&
																shownNewOrb.type === ot.name
															}
															leading={<Icon name="cpu" size={14} />}
															hint={ot.name}
															trailing={
																<>
																	<Badge>{formatOrbCpus(ot.cpus)}</Badge>
																	<Badge>{formatOrbMemory(ot.memoryMB)}</Badge>
																	{typeHasDocker(ot) && <DockerBadge />}
																	{!p.online && (
																		<Badge tone="warn">
																			{t("providers.offline")}
																		</Badge>
																	)}
																</>
															}
															onClick={() => {
																// 选回默认落点即恢复「跟随默认」（不带 provider / 类型，换项目后跟着走）
																patchHomeChoice({
																	executor:
																		newOrbDefault?.provider === p.name &&
																		newOrbDefault.type === ot.name
																			? { kind: "new_orb" }
																			: {
																					kind: "new_orb",
																					provider: p.name,
																					type: ot.name,
																				},
																	runner: null,
																	box: null,
																});
																setPill(null);
															}}
														>
															{p.name}
														</Option>
													)),
												)}
											<RunnerOptions
												pick={runnerPick}
												prompt={prompt}
												onPick={(p) => {
													patchHomeChoice({ runner: p, box: null });
													setError(null);
												}}
											/>
											<BoxOptions
												pick={boxPick}
												onPick={(p) => {
													patchHomeChoice({ box: p, runner: null });
													setError(null);
													setPill(null);
												}}
											/>
										</Popover>
									)}
									{pill === "profile" && showProfile && !assistantTarget && (
										<Popover anchor={profileRef} onClose={() => setPill(null)}>
											<PopoverLabel>{t("newThread.profileTitle")}</PopoverLabel>
											<Option
												selected={shownProfile === ""}
												leading={<Icon name="minusCircle" size={14} />}
												onClick={() => pickProfile("")}
											>
												{t("newThread.profileNone")}
											</Option>
											{profileList.map((p) => (
												<Option
													key={p.id}
													selected={shownProfile === p.id}
													leading={<Icon name="browser" size={14} />}
													trailing={
														p.holder && (
															<Badge tone="warn">
																{t("newThread.profileInUse")}
															</Badge>
														)
													}
													onClick={() => pickProfile(p.id)}
												>
													{p.name}
												</Option>
											))}
										</Popover>
									)}
									{pill === "project" && !assistantTarget && (
										<ProjectPickerPopover
											anchor={projectRef}
											projects={projects.data?.projects ?? []}
											projectId={projectId}
											linkable={linkable}
											linkedChecked={linkedChecked}
											onPick={(id) => {
												patchHomeChoice({ projectId: id });
												setPill(null);
											}}
											onToggleLinked={toggleLinked}
											onCreate={() => {
												setPill(null);
												setCreatingProject(true);
											}}
											onClose={() => setPill(null)}
										/>
									)}
								</div>
							</div>
						</div>
					</div>
					{boxPick && !assistantTarget && (
						<p className="mt-2 text-center text-muted text-sm">
							{t("newThread.boxLive")}
						</p>
					)}
					{dropped.length > 0 && (
						<p
							role="status"
							data-testid="home-dropped"
							className="mt-2 text-center text-muted text-sm"
						>
							{t("newThread.gone.notice", {
								names: dropped.join(t("attachments.nameSep")),
							})}
						</p>
					)}
					{error && (
						<p
							role="alert"
							className="mt-2 flex items-center justify-center gap-1.5 text-err text-sm"
						>
							<Icon name="alert" size={13} className="shrink-0" />
							{error}
						</p>
					)}
					<SetupGuide />
					{compact && <HomeWaiting />}
					{blocked && missing.names.length > 0 && (
						<div className="mt-2">
							<MissingAttachments
								names={missing.names}
								onSend={sendWithoutMissing}
							/>
						</div>
					)}
					{waitingOnline && (
						<div
							role="status"
							data-testid="home-offline"
							className="mt-2 flex items-center justify-center gap-2 text-muted text-sm"
						>
							{t("newThread.offline")}
							<Button size="sm" onClick={() => setWaitingOnline(false)}>
								{t("common.cancel")}
							</Button>
						</div>
					)}
				</div>
			</div>
			<ProfileConflictDialog
				conflict={conflict}
				busy={conflictBusy}
				error={conflictError}
				onChoose={resolveConflict}
				onClose={() => {
					if (!conflictBusy) setConflict(null);
				}}
			/>
			<DirInUseDialog
				conflict={dirConflict}
				busy={dirBusy}
				error={dirError}
				onChoose={resolveDirConflict}
				onClose={() => {
					if (!dirBusy) setDirConflict(null);
				}}
			/>
			{creatingProject && (
				<Suspense fallback={null}>
					<LazyProjectCreateDialog
						onClose={() => setCreatingProject(false)}
						onCreated={(p) => {
							patchHomeChoice({ projectId: p.id });
							setCreatingProject(false);
						}}
					/>
				</Suspense>
			)}
		</Sheet>
	);
}
