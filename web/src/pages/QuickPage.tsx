/**
 * 快速提问小窗（桌面壳 bridge ≥ 19，`lib/quick-host.ts`）：全局快捷键唤起的置顶小窗，加载 `/quick`。
 * 两段式：先是一条输入条（只开全局助手的新对话，选择器内联在输入条里），发送后原地展开成固定尺寸的聊天小窗
 * （整块复用 `ThreadScreen`）。小窗里的任何站内跳转（开 artifact、点线程链接）都交给主窗口，小窗留在 `/quick`。
 * 空闲超过设定的分钟数后再唤起回到输入条，旧对话仍在助手的历史里。
 */
import {
	lazy,
	type ReactNode,
	type RefObject,
	Suspense,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { ApiError } from "../api/client";
import { useCoordinatorStatus } from "../api/coordinator-queries";
import { useAssistantIdentity } from "../api/identity-queries";
import { useLanguageSync } from "../api/language-queries";
import { useMe } from "../api/queries";
import { createAssistantConversation } from "../api/space-queries";
import {
	AttachButton,
	missingAttachments,
	useAttachments,
} from "../components/composer/attachments-core";
import { useSendTitle } from "../components/composer/ComposerParts";
import { FileDropOverlay, useFileDrop } from "../components/composer/FileDrop";
import { WHO } from "../components/composer/HomeHeading";
import { RoleCapsule, type Target } from "../components/composer/RoleCapsule";
import { ErrorBoundary } from "../components/ErrorBoundary";
import { UiOpenHost } from "../components/layout/UiOpenHost";
import { ShareSheetFallback } from "../components/share-sheet/ShareSheetFallback";
import { addPendingPrompt } from "../components/transcript/pending-prompt";
import { ConfirmHost } from "../components/ui/ConfirmHost";
import { ContextMenuHost } from "../components/ui/ContextMenu";
import { AssistantAvatar } from "../components/ui/IdentityAvatar";
import { Icon } from "../components/ui/icons";
import { Button, Spinner } from "../components/ui/primitives";
import { ToastLayer } from "../components/ui/ToastLayer";
import { Toasts } from "../components/ui/Toasts";
import { releaseSplash } from "../lib/boot-splash";
import { assistantThreadPath } from "../lib/bots";
import { DOUBLE_ESC_MS, isSendKey } from "../lib/composer";
import { onFloatMargin } from "../lib/float-surface";
import { isImeKeyEvent, useImeComposition } from "../lib/ime";
import { modalHosts } from "../lib/modal";
import { quickHost } from "../lib/quick-host";
import { formatCombo, isApplePlatform, type KeyCombo } from "../lib/shortcuts";
import { installDrag } from "../lib/window-chrome";
import { realtime } from "../realtime/socket";
import {
	enqueueComposerFiles,
	followSent,
	patchComposerDraft,
	type SentSpan,
	useSentEdits,
	withoutSent,
} from "../state/composer-drafts";
import { quickStore, useQuick } from "../state/quick";
import { connectionStore, useConnection, useIndex } from "../state/stores";
import { showToast } from "../state/toasts";
import { ThreadScreen } from "./ThreadPage";

const LazyAttachmentStrip = lazy(() =>
	import("../components/composer/AttachmentStrip").then((m) => ({
		default: m.AttachmentStrip,
	})),
);

/** 小窗自己的路径。 */
export const QUICK_PATH = "/quick";
/** 输入框最多长到这么多行，再多就在框内滚动。 */
const MAX_LINES = 8;
/** 输入框行高（textarea 的 style 用同一个值）。 */
const LINE_PX = 20;

/** 输入框上下内边距之和（`py-[6px]`）。 */
const INPUT_PAD = 12;
/** 聊天段开新对话（同顶栏的「+」）。 */
const NEW_CHAT_COMBO: KeyCombo = { key: "n", code: "KeyN", mod: true };

/** 开新对话：回到输入条，焦点放进输入框。 */
function newChat(): void {
	quickStore.getState().reset();
	focusInput();
}

/**
 * 聊天段的 Esc：单击收起，但不能吃掉线程页的双击 Esc（忙碌时中断、空闲时回退）。
 * 第一下只记下，过了双击间隔还没有第二下才收起；第二下被中断 / 回退认领就不收起，没人认领就当场收起。
 * 「被认领」= `preventDefault` 了，或没能冒泡到 window（输入框、回退模式、弹层会 `stopPropagation`）：
 * 捕获阶段记下每一下，冒泡阶段记下哪一下到了 window，本轮事件派发完再判定，不依赖监听器的注册顺序。
 * 中间按了别的键（继续打字）就取消收起。
 */
function useChatEscape(): void {
	useEffect(() => {
		let pending: number | undefined;
		let reached: Event | null = null;
		const cancel = () => {
			clearTimeout(pending);
			pending = undefined;
		};
		const hide = () => {
			cancel();
			quickHost?.hide();
		};
		const onCapture = (e: KeyboardEvent) => {
			if (isImeKeyEvent(e)) return;
			if (e.key !== "Escape") {
				if (!["Control", "Meta", "Shift", "Alt"].includes(e.key)) cancel();
				return;
			}
			// 有对话框 / 菜单 / popover 开着：这次 Esc 归它们
			if (
				e.ctrlKey ||
				e.metaKey ||
				e.shiftKey ||
				e.altKey ||
				modalHosts().length > 0 ||
				document.querySelector("[role=menu], [role=listbox], [data-floating]")
			) {
				cancel();
				return;
			}
			if (pending === undefined) {
				const timer = window.setTimeout(hide, DOUBLE_ESC_MS);
				pending = timer;
				setTimeout(() => {
					if (pending === timer && (e.defaultPrevented || reached !== e))
						cancel();
				});
				return;
			}
			cancel();
			setTimeout(() => {
				if (!e.defaultPrevented && reached === e) hide();
			});
		};
		const onBubble = (e: KeyboardEvent) => {
			if (e.key === "Escape") reached = e;
		};
		const offHide = quickHost?.onHide(cancel);
		window.addEventListener("keydown", onCapture, true);
		window.addEventListener("keydown", onBubble);
		return () => {
			window.removeEventListener("keydown", onCapture, true);
			window.removeEventListener("keydown", onBubble);
			offHide?.();
			cancel();
		};
	}, []);
}

/** 按内容定输入框高度，最多 MAX_LINES 行。 */
function fitInput(el: HTMLTextAreaElement): void {
	el.style.height = "auto";
	el.style.height = `${Math.min(el.scrollHeight, MAX_LINES * LINE_PX + INPUT_PAD)}px`;
}

let dragInstalled = false;

/** 聚焦小窗当前形态的输入框（输入条或聊天段的输入区）。 */
function focusInput(): void {
	requestAnimationFrame(() => {
		document
			.querySelector<HTMLTextAreaElement>(
				"[data-quick-input], .float-surface textarea",
			)
			?.focus({ preventScroll: true });
	});
}

/** 小窗页面的根：路由只有 `/quick`，其余路径交给主窗口打开后回到 `/quick`。 */
export function QuickApp(): ReactNode {
	useEffect(() => {
		if (dragInstalled || !quickHost) return;
		dragInstalled = true;
		const host = quickHost;
		// 与主窗口同一套拖动判定（`data-window-drag`、3px 起拖）；双击不最大化
		installDrag(window, (a) => {
			if (a === "startDrag") host.startDrag();
		});
	}, []);
	return (
		<ErrorBoundary>
			<QuickEscape />
			<UiOpenHost canReturn={false} />
			<QuickPage />
			<ContextMenuHost />
			<ConfirmHost />
			<ShareSheetFallback />
			<ToastLayer
				id="toast-layer-actions"
				className="pointer-events-none fixed inset-x-0 bottom-3 z-[60] flex flex-col gap-2 px-3"
			>
				<Toasts />
			</ToastLayer>
		</ErrorBoundary>
	);
}

/** 离开 `/quick` 的站内跳转：交给主窗口打开，小窗回到 `/quick`（不卸载小窗页面，草稿与对话都在）。 */
function QuickEscape(): ReactNode {
	const { pathname, search, hash } = useLocation();
	const navigate = useNavigate();
	useEffect(() => {
		if (pathname === QUICK_PATH) return;
		quickHost?.openMain(pathname + search + hash, false);
		navigate(QUICK_PATH, { replace: true });
	}, [pathname, search, hash, navigate]);
	return null;
}

/** 两种形态共用：只在真正的文件输入框被激活时锁定，避免 label 转发点击时重复触发。 */
function useFileDialog(): void {
	useEffect(() => {
		if (!quickHost) return;
		const host = quickHost;
		let active: HTMLInputElement | null = null;
		const release = () => {
			if (!active) return;
			active.removeEventListener("change", release);
			active.removeEventListener("cancel", release);
			window.removeEventListener("focus", release);
			active = null;
			host.hold(false);
			focusInput();
		};
		const open = ({ target }: MouseEvent) => {
			if (!(target instanceof HTMLInputElement) || target.type !== "file")
				return;
			if (active) return;
			active = target;
			host.hold(true);
			target.addEventListener("change", release);
			target.addEventListener("cancel", release);
			window.addEventListener("focus", release);
		};
		document.addEventListener("click", open, true);
		return () => {
			document.removeEventListener("click", open, true);
			release();
		};
	}, []);
}

function QuickPage(): ReactNode {
	useFileDialog();
	const me = useMe();
	useLanguageSync(me.isSuccess);
	const conn = useConnection((s) => s.status);
	const threadId = useQuick((s) => s.threadId);
	const coordinator = useCoordinatorStatus(me.isSuccess);
	const unavailable = coordinator.data?.available === false;
	const authenticated = Boolean(me.data);
	const meRef = useRef(me);
	meRef.current = me;

	useEffect(() => {
		if (!authenticated) return;
		realtime.connect();
		return () => realtime.close();
	}, [authenticated]);

	// 身份有了结论（成功或失败）就交接启动画面，并告诉壳可以唤起了（失败时唤起看到的是重新连接的提示）
	const pending = me.isPending;
	useEffect(() => {
		if (pending) return;
		releaseSplash();
		quickHost?.ready();
	}, [pending]);

	useEffect(() => {
		if (!quickHost) return;
		const offShow = quickHost.onShow(({ resetMinutes }) => {
			const s = quickStore.getState();
			if (
				s.threadId &&
				resetMinutes > 0 &&
				Date.now() - s.lastActiveAt > resetMinutes * 60_000
			)
				s.reset();
			s.touch();
			s.setShown(true);
			// 登录态失效后主窗口可能已经重新连接（同一份 Cookie）：唤起时重新确认身份，
			// 实时连接因 401 停下了不会自己重连，身份确认后显式再连
			if (
				meRef.current.isError ||
				connectionStore.getState().status === "unauthorized"
			)
				void meRef.current.refetch().then((r) => {
					if (
						r.isSuccess &&
						connectionStore.getState().status === "unauthorized"
					)
						realtime.connect();
				});
			focusInput();
		});
		const offHide = quickHost.onHide(() => {
			const s = quickStore.getState();
			s.touch();
			s.setShown(false);
		});
		return () => {
			offShow();
			offHide();
		};
	}, []);

	if (me.isPending) return null;
	const authLost =
		(me.isError && !me.data) ||
		(me.error instanceof ApiError && me.error.status === 401) ||
		conn === "unauthorized";
	if (authLost) return <QuickAuthLost />;
	return threadId ? (
		<QuickChat threadId={threadId} disabled={unavailable} />
	) : (
		<QuickBar disabled={unavailable} />
	);
}

/** 登录态失效：小窗自己不能重新换取会话，请主人到主窗口重新连接。 */
function QuickAuthLost(): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	useReportHeight(ref);
	return (
		<div
			ref={ref}
			data-window-drag=""
			className="float-surface flex items-center gap-3 px-4 py-3"
		>
			<Icon name="alert" size={16} className="shrink-0 text-warn" />
			<span className="min-w-0 flex-1 truncate text-sm text-muted">
				{t("quick.authLost")}
			</span>
			<Button size="sm" onClick={() => quickHost?.openMain("/", true)}>
				{t("quick.openOryn")}
			</Button>
		</div>
	);
}

/** 量输入条的实际高度报给壳（窗口跟着改高，底边不动）。 */
function useReportHeight(ref: RefObject<HTMLElement | null>): void {
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el || !quickHost) return;
		const host = quickHost;
		let last = 0;
		const report = () => {
			const h = Math.ceil(el.getBoundingClientRect().height);
			if (h === last || h === 0) return;
			last = h;
			host.layout("bar", h);
		};
		report();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(report);
		ro.observe(el);
		return () => ro.disconnect();
	}, [ref]);
}

function QuickBar({ disabled }: { disabled: boolean }): ReactNode {
	const { t } = useTranslation();
	const draft = useQuick((s) => s.draft);
	const [target, setTarget] = useState<Target>({ kind: "assistant" });
	const [pickerOpen, setPickerOpen] = useState(false);
	const [slot, setSlot] = useState<HTMLDivElement | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<string | null>(null);
	const rootRef = useRef<HTMLDivElement>(null);
	const inputRef = useRef<HTMLTextAreaElement>(null);
	// 中文输入法按回车确认英文时不能当作发送（与主输入框同一套判断）
	const ime = useImeComposition();
	const sendTitle = useSendTitle(t("quick.send"));
	const att = useAttachments({ library: true });
	const drop = useFileDrop({
		enabled: !disabled,
		onFiles: (files) => void att.addFiles(files),
	});
	useReportHeight(rootRef);
	// 占位「问 ◉ 名字 任何事…」：原生 placeholder 放不下头像，空草稿时在输入框上叠一层（同首页标题的点名写法）
	const assistantName = useAssistantIdentity().name || t("tabBar.assistant");
	const askLabel = t("quick.placeholder", { who: ` ${assistantName} ` });
	const [askBefore, askAfter = ""] = t("quick.placeholder", {
		who: WHO,
	}).split(WHO);

	// 输入框随内容长高，最多 MAX_LINES 行。宽度变了也要重量：小窗预热时是隐藏的，
	// 那时量到的宽度不对（占位文字折成好几行），显示出来之后才是真实宽度
	// biome-ignore lint/correctness/useExhaustiveDependencies: 草稿变了才重量
	useLayoutEffect(() => {
		const el = inputRef.current;
		if (!el) return;
		fitInput(el);
		if (typeof ResizeObserver === "undefined") return;
		let width = el.clientWidth;
		const ro = new ResizeObserver(() => {
			if (el.clientWidth === width) return;
			width = el.clientWidth;
			fitInput(el);
		});
		ro.observe(el);
		return () => ro.disconnect();
	}, [draft]);

	// Esc：先关选择器，否则收起
	useEffect(() => {
		const onKey = (e: KeyboardEvent) => {
			if (e.key !== "Escape" || isImeKeyEvent(e)) return;
			e.preventDefault();
			if (pickerOpen) setPickerOpen(false);
			else quickHost?.hide();
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [pickerOpen]);

	// 点在输入条四周的阴影边上（Windows）：当作点了窗口外面，跟失焦一样收起
	useEffect(() => onFloatMargin(() => quickHost?.hide()), []);

	// 正在新建对话的那一条，与最新的附件：等应答期间接着写的、加的带进新对话的输入框
	const sending = useRef<SentSpan>({ end: 0 });
	useSentEdits(inputRef, () => sending.current);
	const items = useRef(att.items);
	items.current = att.items;

	const send = async () => {
		const prompt = draft.trim();
		if (busy || disabled || (!prompt && !att.hasFiles)) return;
		if (att.uploading) {
			setError(t("attachments.waitUpload"));
			return;
		}
		const missing = missingAttachments(att.items, "", []).names;
		if (missing.length > 0) {
			setError(
				t("attachments.missing", {
					names: missing.join(t("attachments.nameSep")),
				}),
			);
			return;
		}
		setBusy(true);
		setError(null);
		sending.current = { end: draft.length };
		try {
			const model = target.kind === "assistant" ? target.model : undefined;
			const thread = await createAssistantConversation({
				...(prompt ? { prompt } : {}),
				...(att.fileIds.length > 0 ? { files: att.fileIds } : {}),
				...(att.contents.length > 0 ? { images: att.contents } : {}),
				...(model ? { model: { provider: model.provider, id: model.id } } : {}),
				...(target.thinking ? { thinkingLevel: target.thinking } : {}),
			});
			// 助手的 agent 可能还在启动：转录先以「发送中」气泡显示首条消息
			addPendingPrompt(thread.id, prompt);
			const text = withoutSent(sending.current, quickStore.getState().draft);
			if (text.trim()) patchComposerDraft(thread.id, { text });
			if (sending.current.edited)
				showToast({ text: t("composer.sentStillHere") });
			const added = items.current.filter((i) => !att.items.includes(i));
			enqueueComposerFiles(
				thread.id,
				added.flatMap((i) => i.source ?? []),
			);
			quickStore.getState().setDraft("");
			att.clearSent(items.current);
			quickStore.getState().start(thread.id);
		} catch (e) {
			setError(e instanceof Error ? e.message : String(e));
		} finally {
			setBusy(false);
		}
	};

	const empty = !draft.trim() && !att.hasFiles;
	const ready = !(busy || disabled || att.uploading || empty);
	return (
		<div
			ref={rootRef}
			data-window-drag=""
			data-quick-bar={window.__ORYN_HOST__?.platform}
			className="float-surface relative flex flex-col"
			{...drop.bind}
		>
			<FileDropOverlay active={drop.dragging} compact />
			<div
				ref={setSlot}
				data-window-drag="false"
				className="max-h-[360px] overflow-auto empty:hidden"
			/>
			{att.items.length > 0 && (
				<Suspense fallback={null}>
					<LazyAttachmentStrip
						items={att.items}
						onRemove={(key) => att.remove(key)}
						onRetry={att.retry}
					/>
				</Suspense>
			)}
			<div className="flex items-end gap-0.5 p-[5px]">
				<span className="quick-attach flex h-8 shrink-0 items-center gap-0.5">
					<AttachButton onFiles={(files) => void att.addFiles(files)} />
				</span>
				<div className="relative min-w-0 flex-1">
					<textarea
						ref={inputRef}
						data-quick-input=""
						rows={1}
						value={draft}
						disabled={disabled}
						aria-label={askLabel}
						aria-describedby={error || disabled ? "quick-status" : undefined}
						placeholder={disabled ? t("quick.unavailable") : undefined}
						style={{ lineHeight: `${LINE_PX}px` }}
						className="block min-h-8 w-full resize-none bg-transparent px-1.5 py-[6px] text-[14px] text-fg caret-accent outline-none placeholder:text-faint focus-visible:outline-none disabled:cursor-default"
						onChange={(e) => {
							followSent(sending.current, draft, e.target.value);
							quickStore.getState().setDraft(e.target.value);
						}}
						onPaste={(e) => {
							const files = [...e.clipboardData.files];
							if (files.length === 0) return;
							e.preventDefault();
							void att.addFiles(files);
						}}
						onCompositionStart={ime.onCompositionStart}
						onCompositionEnd={ime.onCompositionEnd}
						onBlur={ime.onBlur}
						onKeyDown={(e) => {
							if (ime.shouldIgnoreKeyDown(e)) return;
							if (!isSendKey(e.nativeEvent)) return;
							e.preventDefault();
							void send();
						}}
					/>
					{draft === "" && !disabled && (
						// 不接收指针：点上去落在下面的输入框里；名字过长时截断名字，前后文字不缩
						<span
							aria-hidden="true"
							data-testid="quick-placeholder"
							className="pointer-events-none absolute inset-x-0 top-0 flex h-8 items-center overflow-hidden whitespace-nowrap px-1.5 text-[14px] text-faint"
						>
							<span className="shrink-0">{askBefore}</span>
							<span className="mx-1 inline-flex min-w-0 items-center gap-1.5">
								<AssistantAvatar size={20} shape="circle" />
								<span className="min-w-0 truncate">{assistantName}</span>
							</span>
							<span className="shrink-0">{askAfter}</span>
						</span>
					)}
				</div>
				<span className="flex h-8 shrink-0 items-center">
					<RoleCapsule
						value={target}
						onChange={(next) => {
							if (next.kind === "assistant") setTarget(next);
						}}
						allowAssistant
						assistantOnly
						shape="circle"
						open={pickerOpen}
						onOpenChange={setPickerOpen}
						renderPicker={(picker) =>
							slot ? createPortal(picker, slot) : null
						}
					/>
				</span>
				<button
					type="button"
					title={sendTitle}
					aria-label={t("quick.send")}
					disabled={!ready}
					onClick={() => void send()}
					className={`ml-0.5 inline-flex size-8 shrink-0 items-center justify-center rounded-full transition-[background-color,color,scale] duration-150 ease-out active:scale-95 disabled:pointer-events-none ${
						ready || busy
							? "bg-accent text-accent-fg hover:brightness-110"
							: "bg-hover text-ghost"
					}`}
				>
					{busy ? (
						<Spinner size={13} />
					) : (
						<Icon name="send" size={15} weight="bold" />
					)}
				</button>
			</div>
			{(error || disabled) && (
				<p
					id="quick-status"
					role={error ? "alert" : "status"}
					className="flex items-center gap-1.5 border-border border-t px-4 py-1.5 text-[12px] text-muted"
				>
					<Icon
						name="alert"
						size={12}
						className={`shrink-0 ${error ? "text-err" : "text-warn"}`}
					/>
					<span className="min-w-0 flex-1 truncate">
						{error ?? t("quick.unavailableHint")}
					</span>
				</p>
			)}
		</div>
	);
}

function QuickChat({
	threadId,
	disabled,
}: {
	threadId: string;
	disabled: boolean;
}): ReactNode {
	const shown = useQuick((s) => s.shown);
	useLayoutEffect(() => {
		quickHost?.layout("chat", 0);
		focusInput();
	}, []);
	// ThreadScreen 挂载时自己 focus 一次；小窗收起时取消，不然隐藏的小窗会让回复不计未读、不弹通知
	useEffect(() => {
		realtime.focus(shown ? threadId : null);
	}, [shown, threadId]);
	useChatEscape();
	useEffect(() => {
		const onKey = (e: KeyboardEvent) => {
			if (isImeKeyEvent(e) || !(e.ctrlKey || e.metaKey)) return;
			const key = e.key.toLowerCase();
			if (!e.shiftKey && !e.altKey && key === "n") {
				e.preventDefault();
				newChat();
			} else if (key === "w") {
				e.preventDefault();
				quickHost?.hide();
			}
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, []);
	return (
		<div className="float-surface quick-chat flex h-dvh min-w-0 flex-col">
			<ThreadScreen
				threadId={threadId}
				variant="coordinator"
				header={({ veil }) => <QuickHeader threadId={threadId} veil={veil} />}
				edgeRight={false}
				disabled={disabled}
			/>
		</div>
	);
}

function QuickHeader({
	threadId,
	veil,
}: {
	threadId: string;
	veil: number;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[threadId]);
	const title = thread?.title.trim() || t("quick.newChat");
	const button =
		"inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-faint transition-colors duration-150 hover:bg-hover hover:text-fg";
	return (
		<header data-window-drag="" className="quick-header relative isolate">
			<div aria-hidden className="veil" style={{ height: veil }}>
				<i />
				<i />
				<i />
			</div>
			<div className="veil-host flex h-12 items-center gap-1 pr-3 pl-5">
				<span className="min-w-0 flex-1 truncate font-medium text-sm text-fg">
					{title}
				</span>
				<button
					type="button"
					className={button}
					title={`${t("quick.newChat")} (${formatCombo(NEW_CHAT_COMBO)})`}
					aria-label={t("quick.newChat")}
					aria-keyshortcuts={isApplePlatform() ? "Meta+N" : "Control+N"}
					onClick={newChat}
				>
					<Icon name="plus" size={16} />
				</button>
				<button
					type="button"
					className={button}
					title={t("quick.openInMain")}
					aria-label={t("quick.openInMain")}
					onClick={() => {
						quickHost?.openMain(
							thread
								? assistantThreadPath(thread)
								: `/assistant/${encodeURIComponent(threadId)}`,
							true,
						);
						quickStore.getState().reset();
					}}
				>
					<Icon name="external" size={15} />
				</button>
				<button
					type="button"
					className={button}
					title={`${t("quick.close")} (Esc)`}
					aria-label={t("quick.close")}
					onClick={() => quickHost?.hide()}
				>
					<Icon name="close" size={15} />
				</button>
			</div>
		</header>
	);
}
