/** 通用界面元件：按钮、快捷键胶囊、对话框、菜单、表单控件（含复选框/单选）、迷你曲线、状态图标、标签页样式。 */

import i18n, { type TFunction } from "i18next";
import {
	type ButtonHTMLAttributes,
	type ComponentProps,
	Fragment,
	type InputHTMLAttributes,
	memo,
	type KeyboardEvent as ReactKeyboardEvent,
	type ReactNode,
	type Ref,
	type TextareaHTMLAttributes,
	useCallback,
	useEffect,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { ApiError, type Schemas, type ThreadState } from "../../api/client";
import { diagnoseFailure, type Failure } from "../../lib/action-error";
import { useLayerBack } from "../../lib/back-guard";
import { confirmDiscard } from "../../lib/dialog-draft";
import { isImeKeyEvent } from "../../lib/ime";
import { isPhone } from "../../lib/landscape";
import { holdsLongEdit } from "../../lib/leave-page";
import {
	focusablesIn,
	isTopModal,
	modalHosts,
	OVER_MODAL,
	onToastClose,
	overlayRoot,
	pushModal,
	trapTab,
} from "../../lib/modal";
import type { NativeHint } from "../../lib/native-header";
import { type Review, reviewStateLabel, shownState } from "../../lib/review";
import { moveFocus } from "../../lib/roving";
import { useCoarsePointer } from "../../lib/viewport";
import {
	type WorkRepos,
	workAlert,
	workStateDetails,
} from "../../lib/work-state";
import { Floating } from "./Floating";
import { Icon, type IconName } from "./icons";
import { MenuSheet } from "./MenuSheet";
import type { PanelSpec } from "./menu-panel";
import { OrbBead } from "./OrbBead";
import { useRevealAlert } from "./reveal-alert";
import { SlideAway, useDragClose, useKeyboardGlide } from "./sheet-motion";
import "./float-box.css";

type Variant = "primary" | "accent" | "secondary" | "soft" | "ghost" | "danger";

const VARIANT: Record<Variant, string> = {
	primary: "bg-ink text-ink-fg shadow-xs hover:opacity-90",
	accent: "bg-accent text-accent-fg shadow-xs hover:brightness-110",
	secondary: "border border-border bg-panel text-fg shadow-xs hover:bg-hover",
	// 淡底无描边：嵌在视图等已有外框的卡片里用
	soft: "bg-fg/6 text-fg hover:bg-fg/10",
	ghost: "text-muted hover:bg-hover hover:text-fg",
	danger: "border border-err/30 bg-err/5 text-err hover:bg-err/10",
};

/**
 * 禁用态：墨色主按钮半透明后在深色下成了浑浊的灰块，改成内嵌井底 + 细描边 + faint 字（明暗都读作「暂不可用」）；
 * 强调色按钮只降不透明度，保留强调色身份；其余照常半透明。`dim:` = 原生 disabled，或带原因的不能点（见 {@link Button}）。
 */
const DISABLED: Record<Variant, string> = {
	primary:
		"dim:bg-inset dim:text-faint dim:opacity-100 dim:shadow-none dim:inset-ring-1 dim:inset-ring-border",
	accent: "dim:opacity-50 dim:brightness-100",
	secondary: "dim:opacity-50 dim:bg-panel",
	soft: "dim:opacity-50 dim:bg-fg/6",
	ghost: "dim:opacity-50 dim:bg-transparent dim:text-muted",
	danger: "dim:opacity-50 dim:bg-err/5",
};

interface ActionProps extends ButtonHTMLAttributes<HTMLButtonElement> {
	/**
	 * 这个按钮的操作正在进行：转圈占图标位（没有图标就盖在文字上，宽度不变），点击无效，焦点留在按钮上。
	 */
	busy?: boolean;
	/** 几个按钮（或一列行）共用一个「进行中」标记时用它代替 `busy`：最后点的那个转圈，其余变灰。 */
	pending?: boolean;
	/** 不能点的原因：悬停、聚焦、点按时在按钮旁显示。只在 `disabled` 时起作用。 */
	disabledReason?: string;
	ref?: Ref<HTMLButtonElement>;
}

export interface ButtonProps extends ActionProps {
	variant?: Variant;
	size?: "sm" | "md";
	icon?: IconName;
}

/** 按钮的类名（不含调用方的 className）：给外观要与按钮一致的链接等元素复用。 */
export function buttonClass(
	variant: Variant = "secondary",
	size: "sm" | "md" = "md",
): string {
	const sz =
		size === "sm" ? "h-7 px-2.5 text-xs gap-1" : "h-8 px-3 text-sm gap-1.5";
	// 按钮高度固定，文字换行只会溢出；中文在任意两字之间都可断行，不禁止换行时 flex 行里的按钮会被挤成一字一行
	return `tap inline-flex select-none items-center justify-center whitespace-nowrap rounded-md font-medium transition-[background-color,box-shadow,scale,color] duration-150 ease-out active:scale-[0.98] dim:active:scale-100 ${sz} ${VARIANT[variant]} ${DISABLED[variant]}`;
}

/** 忙碌时把图标或文字换成转圈，占位不变。 */
function BusySwap({
	size,
	children,
}: {
	size: number;
	children: ReactNode;
}): ReactNode {
	return (
		<span className="relative inline-flex min-w-0 items-center gap-[inherit]">
			<span className="busy-out inline-flex min-w-0 items-center gap-[inherit]">
				{children}
			</span>
			<span
				aria-hidden
				className="busy-in absolute inset-0 grid place-items-center"
			>
				<Spinner size={size} />
			</span>
		</span>
	);
}

/** 会引起等待的按钮（带 `busy` 或 `pending`）里最后被点的那个。确认框的按钮两样都不带，所以先弹确认再执行时仍认得最初那个。 */
let lastPressed: HTMLButtonElement | null = null;

/** 把 `busy` / `pending` 合成这个按钮自己的忙碌与禁用。 */
function usePressState({
	busy = false,
	pending = false,
	disabled = false,
	ref,
}: ActionProps) {
	const { inner, set } = useMergedRef<HTMLButtonElement>(ref);
	const mine = useRef(false);
	if (!pending) {
		// 这次结束了：下一次「进行中」若不是点它引起的，不能再认它
		if (mine.current && inner.current === lastPressed) lastPressed = null;
		mine.current = false;
	} else if (inner.current && inner.current === lastPressed)
		mine.current = true;
	const spinning = busy || mine.current;
	return { inner, set, spinning, off: !spinning && (disabled || pending) };
}

/**
 * `Button` / `IconButton` 共用的行为。
 * - `busy`：拦下点击（含回车提交表单时浏览器代发的那次），不用原生 `disabled`，焦点不丢。
 * - `disabledReason`：原生 disabled 的按钮收不到焦点和点按，触屏也看不到 `title`，所以改用 `aria-disabled`。
 */
function ActionButton({
	press: { inner, set, spinning, off },
	disabledReason,
	title,
	onClick,
	busy,
	pending,
	disabled,
	ref: _ref,
	children,
	...rest
}: ActionProps & {
	press: ReturnType<typeof usePressState>;
}): ReactNode {
	const [tip, setTip] = useState(false);
	const tipId = useId();
	const why = (off && disabled && disabledReason) || undefined;
	useEffect(() => {
		if (!tip) return;
		// 触屏的 Safari 点按钮不给焦点，也就没有失焦：点到别处时自己收起
		const onDown = (e: PointerEvent) => {
			if (!inner.current?.contains(e.target as Node)) setTip(false);
		};
		document.addEventListener("pointerdown", onDown);
		return () => document.removeEventListener("pointerdown", onDown);
	}, [tip, inner]);
	const blocked = spinning || why !== undefined;
	return (
		<>
			<button
				type="button"
				{...rest}
				ref={set}
				title={why ? undefined : title}
				disabled={off && why === undefined}
				aria-busy={spinning || rest["aria-busy"]}
				aria-disabled={blocked || rest["aria-disabled"]}
				aria-describedby={why && tip ? tipId : rest["aria-describedby"]}
				data-dim={why ? "" : undefined}
				onClick={
					blocked
						? (e) => {
								e.preventDefault();
								e.stopPropagation();
								if (why) setTip(true);
							}
						: (e) => {
								if (pending !== undefined || busy !== undefined)
									lastPressed = e.currentTarget;
								onClick?.(e);
							}
				}
				onPointerEnter={(e) => {
					rest.onPointerEnter?.(e);
					if (why && e.pointerType === "mouse") setTip(true);
				}}
				onPointerLeave={(e) => {
					rest.onPointerLeave?.(e);
					if (e.pointerType === "mouse") setTip(false);
				}}
				onFocus={(e) => {
					rest.onFocus?.(e);
					if (why && e.currentTarget.matches(":focus-visible")) setTip(true);
				}}
				onBlur={(e) => {
					rest.onBlur?.(e);
					setTip(false);
				}}
			>
				{children}
			</button>
			{why && tip && (
				<Floating
					id={tipId}
					role="tooltip"
					anchor={inner}
					side="top"
					gap={6}
					motion={false}
					className="glass-solid pointer-events-none w-max max-w-64"
					bodyClassName="px-2.5 py-1.5 text-fg text-xs text-pretty"
				>
					{why}
				</Floating>
			)}
		</>
	);
}

export function Button({
	variant = "secondary",
	size = "md",
	icon,
	className = "",
	children,
	...rest
}: ButtonProps) {
	const glyph = size === "sm" ? 13 : 15;
	const press = usePressState(rest);
	return (
		<ActionButton
			data-variant={variant}
			{...rest}
			press={press}
			className={`${buttonClass(variant, size)} ${className}`}
		>
			{icon &&
				(press.spinning ? (
					<BusySwap size={glyph - 1}>
						<Icon name={icon} size={glyph} />
					</BusySwap>
				) : (
					<Icon name={icon} size={glyph} />
				))}
			{press.spinning && !icon ? (
				<BusySwap size={glyph - 1}>{children}</BusySwap>
			) : (
				children
			)}
		</ActionButton>
	);
}

const BOX = { xs: "h-6 w-6", sm: "h-7 w-7", md: "h-8 w-8" } as const;
/** 图标随外框定大小，同一种按钮处处一样大 */
const GLYPH = { xs: 14, sm: 15, md: 16 } as const;

export interface IconButtonProps extends ActionProps {
	icon: IconName;
	label: string;
	active?: boolean;
	/** 图标尺寸（px）；缺省随外框走，一般不用给 */
	size?: number;
	/** 按钮外框：md=32px（默认）、sm=28px、xs=24px。className 里的 h-/w- 不能覆盖它，需改尺寸时用这个 */
	box?: "xs" | "sm" | "md";
}

export function IconButton({
	icon,
	label,
	active,
	box = "md",
	size = GLYPH[box],
	className = "",
	...rest
}: IconButtonProps) {
	const glyph = <Icon name={icon} size={size} />;
	const press = usePressState(rest);
	return (
		<ActionButton
			press={press}
			aria-label={label}
			title={label}
			aria-pressed={active}
			{...rest}
			className={`tap inline-flex ${BOX[box]} shrink-0 [--tap-x:-2px] items-center justify-center rounded-sm text-muted transition-[background-color,color,scale] duration-150 ease-out hover:bg-hover hover:text-fg active:scale-95 dim:bg-transparent dim:text-muted dim:opacity-40 dim:active:scale-100 ${active ? "bg-active text-fg" : ""} ${className}`}
		>
			{press.spinning ? <BusySwap size={size - 2}>{glyph}</BusySwap> : glyph}
		</ActionButton>
	);
}

export function Kbd({ children }: { children: ReactNode }) {
	return (
		<kbd className="rounded border border-border bg-panel px-1 font-mono text-2xs text-faint leading-4 shadow-xs">
			{children}
		</kbd>
	);
}

export const Spinner = memo(function Spinner({ size = 14 }: { size?: number }) {
	return (
		<span
			role="status"
			className="inline-block animate-spin rounded-full border-[1.5px] border-current border-t-transparent will-change-transform"
			style={{ width: size, height: size }}
		/>
	);
});

/**
 * 模态对话框：Esc / 点遮罩关闭；手机上从底部浮起来，离屏幕边 8、四角跟着屏幕走（float-box.css），能往下拖着收。
 * 版式：一整块纸面，标题、正文、按钮之间不画分隔线，只靠留白分层；四边 20px 内边距配 32px 圆角（正文里的卡片用
 * 12px 圆角，与外框同心）；标题 16px 半粗，关闭按钮是右上角的小圆钮。正文超高时只有正文滚动。
 * 渲染到 body 下（有元素全屏时渲染进全屏元素，打开那一刻定下，见 `overlayRoot`）；打开时把焦点移入对话框、Tab 在其中循环、背景 `inert`，关闭后焦点回到打开前的元素。
 * 不给 `onClose` 即不可关闭（必须在正文或按钮里作出选择）：没有关闭钮，Esc 与点遮罩都不起作用。
 */
export function Dialog({
	open,
	onClose,
	title,
	children,
	footer,
	wide,
	size,
	wrapTitle,
	confirm = false,
	header,
	actions,
	divided,
	bodyTestId,
	panel: isPanel = false,
	unsaved,
	onBackKey,
	gate = false,
}: {
	open: boolean;
	onClose?: () => void;
	title: ReactNode;
	children: ReactNode;
	footer?: ReactNode;
	wide?: boolean;
	/** `xl`：分栏类对话框（≈1024px，如 btw 话题列表 + 详情）；优先于 `wide`，窄屏同样全宽底部弹出。 */
	size?: "xl";
	/** 标题折行而不是单行截断：确认框的标题是带名字的问句，截断会吞掉关键信息 */
	wrapTitle?: boolean;
	/** 确认框：窄一些，右上角没有关闭（底下就有「取消」） */
	confirm?: boolean;
	/** 自定义页头内容（替代默认的单行标题；`title` 仍作为对话框的读屏名，传字符串）。内容里应自带标题元素。 */
	header?: ReactNode;
	/** 标题行右侧、关闭钮之前的操作 */
	actions?: ReactNode;
	/** 页头与页脚各加一道发丝线，和滚动的正文分开（正文长、页脚是一组操作时用） */
	divided?: boolean;
	/** 正文滚动体的 `data-testid`（截图的溢出断言量的是真正的滚动体） */
	bodyTestId?: string;
	/** 操作面板的底座（`ActionPanel` 的 `ActionSheet`）：页头、正文的留边和滚动都自己管，电脑上也有收起的过渡 */
	panel?: boolean;
	/**
	 * 里面有没有还没保存的内容；为 false 时换页不用先确认（`lib/leave-page.ts`）。不给就当作可能有，
	 * 并由对话框自己按输入框判断：写了长内容时，Esc、点遮罩与右上角关闭先确认（{@link holdsLongEdit}）。给了的由调用方确认。
	 * 正文里另有自己状态的部分（不算进这个值的）要自己标 `data-unsaved`。
	 */
	unsaved?: boolean;
	/** 手机上按返回键时做什么（如先退回对话框里的上一页）；不给就和右上角关闭一样 */
	onBackKey?: (() => void) | undefined;
	/** 一直关不掉、必须选一个的门（不是正在提交）：返回键照旧离开下面那一页，不把人困住；门在下一页还在 */
	gate?: boolean;
}) {
	const { t } = useTranslation();
	const hostRef = useRef<HTMLDivElement>(null);
	/** 同 `hostRef`，但卸下时不先清空（`SlideAway` 要用） */
	const liveRef = useRef<HTMLDivElement>(null);
	const panelRef = useRef<HTMLDivElement>(null);
	const bodyRef = useRef<HTMLDivElement>(null);
	useRevealAlert(panelRef, bodyRef, open);
	const requestClose = () => {
		if (
			unsaved !== undefined ||
			!panelRef.current ||
			!holdsLongEdit(panelRef.current)
		) {
			onClose?.();
			return;
		}
		void confirmDiscard(t).then((ok) => {
			if (ok) onCloseRef.current?.();
		});
	};
	const onCloseRef = useRef(onClose);
	onCloseRef.current = onClose;
	const requestCloseRef = useRef(requestClose);
	requestCloseRef.current = requestClose;
	useDragClose(panelRef, requestClose, open && !!onClose && !confirm);
	useKeyboardGlide(panelRef, open);
	useLayerBack(open && !gate, () => {
		// 里面还开着菜单（开着才挂载）：先收菜单
		if (hostRef.current?.querySelector("[data-floating]")) {
			hostRef.current.dispatchEvent(
				new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
			);
			return;
		}
		if (onBackKey) onBackKey();
		else requestCloseRef.current();
	});
	// 触发者要在提交之前取：内容里的 autoFocus 在子元素提交时就抢走焦点，早于下面的 layout effect。
	// 打开那次渲染里记下（关闭时清掉），对话框随打开才挂载（`open` 恒为 true）也成立。
	const openerRef = useRef<HTMLElement | null | undefined>(undefined);
	if (!open) openerRef.current = undefined;
	else if (openerRef.current === undefined)
		openerRef.current =
			document.activeElement instanceof HTMLElement
				? document.activeElement
				: null;
	// 挂载点随打开定下：打开期间全屏进出不把对话框换个父节点重建（会丢掉输入）
	const rootRef = useRef<HTMLElement | null>(null);
	if (!open) rootRef.current = null;
	else if (!rootRef.current) rootRef.current = overlayRoot();
	useLayoutEffect(() => {
		const host = hostRef.current;
		const panel = panelRef.current;
		if (!open || !host || !panel) return;
		// 兜底：记下的元素已在对话框里（不该发生），就不还原到它
		const opener = openerRef.current;
		const previous = opener && !host.contains(opener) ? opener : null;
		const release = pushModal(host);
		liveRef.current = host;
		// 内容里的 autoFocus 已生效则不动；否则聚焦正文第一个可聚焦元素，再退到面板本身
		if (!panel.contains(document.activeElement)) {
			const first =
				(bodyRef.current && focusablesIn(bodyRef.current)[0]) ??
				focusablesIn(panel)[0];
			// 第一个可聚焦元素可能在长正文下方，不跟着滚过去
			(first ?? panel).focus({ preventScroll: true });
		}
		const onKey = (e: KeyboardEvent) => {
			if (!isTopModal(host)) return;
			// 输入法组字中的 Esc 是取消组字，不是关对话框
			if (e.key === "Escape") {
				if (!isImeKeyEvent(e)) requestCloseRef.current();
			} else trapTab(e, panel);
		};
		window.addEventListener("keydown", onKey);
		return () => {
			window.removeEventListener("keydown", onKey);
			release();
			// 从提示层打开、下面还有模态：`release` 已把焦点交还那层模态，再拉回提示层的话模态自己的按键就不起作用了
			if (modalHosts().length > 0 && previous?.closest(`[${OVER_MODAL}]`))
				return;
			// 打开前的焦点可能早已滚出屏幕（点过顶上的筛选再往下翻），还给它时不把列表拉回去
			if (previous?.isConnected) previous.focus({ preventScroll: true });
		};
	}, [open]);
	if (!open) return null;
	return createPortal(
		<div
			ref={hostRef}
			data-dialog=""
			className="float-host fixed inset-0 z-50 flex items-end justify-center sm:items-center"
		>
			<SlideAway host={liveRef} always={isPanel} />
			{onClose ? (
				<button
					type="button"
					tabIndex={-1}
					aria-label={t("common.close")}
					className="absolute inset-0 bg-scrim backdrop-blur-[3px]"
					onClick={requestClose}
				/>
			) : (
				<div
					aria-hidden
					className="absolute inset-0 bg-scrim backdrop-blur-[3px]"
				/>
			)}
			<div
				ref={panelRef}
				role="dialog"
				aria-modal="true"
				data-leave-free={unsaved === false ? "" : undefined}
				data-drag={onClose && !confirm ? "" : undefined}
				tabIndex={-1}
				aria-label={typeof title === "string" ? title : undefined}
				className={`float-box relative flex flex-col shadow-xl outline-none ring-1 ring-[var(--glass-line)] ${
					isPanel
						? "float-sheet"
						: `pop-in w-full rounded-xl bg-panel ${size === "xl" ? "sm:max-w-5xl" : wide ? "sm:max-w-3xl" : confirm ? "sm:max-w-[25rem]" : "sm:max-w-lg"}`
				}`}
			>
				<div
					className={
						isPanel
							? "fs-bar"
							: `flex items-start gap-3 pt-5 pr-4 pl-(--dialog-x) max-sm:pr-3.5 ${divided ? "border-border/70 border-b pb-4 max-sm:pb-3" : "pb-2"}`
					}
				>
					{header ? (
						<div className="min-w-0 flex-1">{header}</div>
					) : (
						<h2
							className={`min-w-0 flex-1 pt-0.5 font-semibold text-base text-fg tracking-tight ${wrapTitle ? "text-pretty break-words" : "truncate"}`}
						>
							{title}
						</h2>
					)}
					{actions}
					{onClose && isPanel && (
						<button
							type="button"
							aria-label={t("common.close")}
							className="fs-round"
							onClick={requestClose}
						>
							<i>
								<Icon name="close" size={14} />
							</i>
						</button>
					)}
					{onClose && !isPanel && !confirm && (
						<IconButton
							icon="close"
							box="sm"
							label={t("common.close")}
							className="-mt-0.5 rounded-full! bg-inset"
							onClick={requestClose}
						/>
					)}
				</div>
				<div
					ref={bodyRef}
					data-testid={bodyTestId}
					className={
						isPanel
							? "flex min-h-0 flex-1 flex-col"
							: `min-h-0 flex-1 overflow-y-auto overscroll-contain px-(--dialog-x) ${divided ? "py-4" : `pt-1 ${footer ? "pb-2 max-sm:pb-4" : "pb-5 max-sm:pb-[var(--float-foot,1rem)]"}`}`
					}
				>
					{children}
				</div>
				{footer && (
					<div
						className={`float-foot flex flex-wrap justify-end gap-2 px-(--dialog-x) pb-5 ${divided ? "border-border/70 border-t pt-4 max-sm:pt-3" : "pt-3 max-sm:pt-1"}`}
					>
						{footer}
					</div>
				)}
			</div>
		</div>,
		rootRef.current ?? document.body,
	);
}

export interface MenuItem {
	key: string;
	label: ReactNode;
	icon?: IconName;
	/** 自定义前置图形（如思考级别圆圈）；与 `icon` 二选一 */
	leading?: ReactNode;
	/** 整行自己排版（如网页来源的图标、标题与域名）：给出时取代图标、文案与行尾提示，所在子菜单放宽。 */
	card?: ReactNode;
	/** 单选菜单项：给出时为 `menuitemradio`，选中项右侧打勾 */
	checked?: boolean;
	/** 开关现在开没开：手机的操作面板里画成开关，点了不关面板；下拉里自己用 `hint` 打勾 */
	on?: boolean;
	danger?: boolean;
	disabled?: boolean;
	onSelect?: () => void;
	children?: MenuItem[];
	hint?: ReactNode;
	/** 额外的 `data-*` 属性（测试与验收脚本的选择器，如统计页范围菜单的 `data-range`） */
	attrs?: Record<`data-${string}`, string>;
	/** 悬停提示（如置灰的原因）。 */
	title?: string;
	/** 有 `children` 时：展开子菜单后排在最上面的一块说明（不可点，如消息来源的投递状态）。 */
	note?: ReactNode;
	/** 与上一项之间画一条分隔线（顶层分组） */
	divider?: boolean;
	/** 子菜单里的分组标题：连续同名的项归为一组，组前显示这行小标题（读屏读作组名）。 */
	section?: string;
	/** iOS 原生页头菜单用的补充（lib/native-header.ts）：label 不是字符串时必须给 native.label */
	native?: NativeHint;
}

/** 按 `section` 把连续的行切成段；没有 section 的行自成无标题段。`index` 是行在原列表里的下标。 */
export function menuSections<T>(
	rows: readonly T[],
	sectionOf: (row: T) => string | undefined,
): { section: string | undefined; rows: { row: T; index: number }[] }[] {
	const out: {
		section: string | undefined;
		rows: { row: T; index: number }[];
	}[] = [];
	for (const [index, row] of rows.entries()) {
		const section = sectionOf(row);
		const last = out.at(-1);
		if (last && section !== undefined && last.section === section)
			last.rows.push({ row, index });
		else out.push({ section, rows: [{ row, index }] });
	}
	return out;
}

/** 子菜单的一段：有标题时包成带名字的 group，标题是一行小字。 */
export function MenuSection({
	label,
	children,
}: {
	label: string | undefined;
	children: ReactNode;
}): ReactNode {
	const id = useId();
	if (label === undefined) return children;
	return (
		// biome-ignore lint/a11y/useSemanticElements: 菜单里的分组是 ARIA 菜单组（group 内放 menuitem），不是表单的 fieldset
		<div role="group" aria-labelledby={id}>
			<div id={id} className="px-2 pt-2 pb-1 font-medium text-2xs text-faint">
				{label}
			</div>
			{children}
		</div>
	);
}

/** 菜单面板的宽度：有自己排版的行（`card`）时用固定的宽版，否则随内容、不窄于 `min`。 */
export function menuWidth(items: readonly MenuItem[], min: string): string {
	return items.some((i) => i.card !== undefined)
		? "w-88 max-w-[calc(100vw-16px)]"
		: `w-max ${min} max-w-72`;
}

/** 子菜单顶部的说明块：内凹的浅托盘，不可点。 */
export function MenuNote({ children }: { children: ReactNode }): ReactNode {
	return (
		<div
			role="note"
			className="m-0.5 mb-1 flex flex-col gap-1.5 rounded-md bg-[color-mix(in_oklab,var(--inset)_75%,var(--panel))] px-3 py-2.5 text-xs shadow-[var(--porcelain-tray)]"
		>
			{children}
		</div>
	);
}

/**
 * 菜单按钮模式：选中或 Esc 关闭后焦点回到触发钮（容器里的第一个可聚焦元素）。选中的菜单项随菜单卸载，
 * 焦点留在它上面会掉到 body；随后弹出的确认框等也会把这个已卸载的元素记成「打开者」，关闭后无处可还。
 */
function focusMenuTrigger(root: HTMLElement | null) {
	root
		?.querySelector<HTMLElement>(
			"button, a[href], [tabindex]:not([tabindex='-1'])",
		)
		?.focus({ preventScroll: true });
}

const MENU_ITEMS = '[role^="menuitem"]';

/**
 * 下拉菜单（支持一级子菜单）；`side="top"` 时向上展开（贴近输入坞的消息菜单）。
 * `header`：顶层菜单项之上的一块内容（如 Profile 菜单的头部卡片），只在顶层显示；其中的按钮或链接被点击后菜单关闭、
 * 焦点回到触发钮（同选中菜单项）。`footer`：菜单项之下的一段说明（不可点，只在顶层显示）。
 * `panel`：菜单里不是一列项目，而是自己排版的一组操作（{@link ActionPanel}），取代 `items`。
 * `sheet`：手机上不贴着按钮弹，改成浮起来的操作面板，项目仍是同一份 `items`；打开时才求值。
 * `className` 加在根元素上（默认是块级的 relative 容器）。
 * 键盘：↑ ↓ Home End 在菜单项间移动，→ 进子菜单，← 返回；用键盘打开时焦点直接落到第一项，用鼠标打开时按 ↓ 进入。
 */
export function Menu({
	trigger,
	items = [],
	panel,
	sheet,
	align = "right",
	side = "bottom",
	header,
	footer,
	className = "",
	onOpenChange,
}: {
	trigger: (props: {
		onClick: () => void;
		"aria-expanded": boolean;
		"aria-haspopup": "menu";
	}) => ReactNode;
	items?: MenuItem[];
	/** `close`：关掉菜单并把焦点还给触发钮 */
	panel?: (close: () => void) => ReactNode;
	sheet?: () => PanelSpec;
	align?: "left" | "right";
	side?: "top" | "bottom";
	header?: ReactNode;
	footer?: ReactNode;
	className?: string;
	onOpenChange?: (open: boolean) => void;
}) {
	const [open, setOpen] = useState(false);
	// 打开那一刻定下：开着时转屏不换样子
	const [asSheet, setAsSheet] = useState(false);
	const onOpenChangeRef = useRef(onOpenChange);
	onOpenChangeRef.current = onOpenChange;
	const told = useRef(open);
	useEffect(() => {
		if (told.current === open) return;
		told.current = open;
		onOpenChangeRef.current?.(open);
	}, [open]);
	const [sub, setSub] = useState<string | null>(null);
	const ref = useRef<HTMLDivElement>(null);
	useEffect(() => {
		if (!open || asSheet) return;
		const onDown = (e: MouseEvent) => {
			if (
				ref.current &&
				!ref.current.contains(e.target as Node) &&
				!onToastClose(e.target)
			)
				setOpen(false);
		};
		// 捕获阶段拦下 Escape：只关菜单，不再传给外层（对话框在 window 冒泡阶段监听 Escape，否则会被一起关掉）
		const onKey = (e: KeyboardEvent) => {
			if (e.key !== "Escape") return;
			e.stopPropagation();
			if (ref.current?.contains(document.activeElement))
				focusMenuTrigger(ref.current);
			setOpen(false);
		};
		document.addEventListener("mousedown", onDown);
		window.addEventListener("keydown", onKey, true);
		return () => {
			document.removeEventListener("mousedown", onDown);
			window.removeEventListener("keydown", onKey, true);
		};
	}, [open, asSheet]);
	const enter = () =>
		ref.current
			?.querySelector<HTMLElement>(`${MENU_ITEMS}:not(:disabled)`)
			?.focus();
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在打开时跑一次
	useEffect(() => {
		if (!open) return;
		// 用键盘从触发钮打开（焦点环看得见）；从输入框旁边点开时焦点还在输入框里，不能抢
		const at = document.activeElement;
		if (ref.current?.contains(at) && at?.matches(":focus-visible")) enter();
	}, [open]);
	const shownSub = useRef(sub);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在进出子菜单时跑
	useEffect(() => {
		// 进出子菜单时原来的那行已卸载，焦点掉到 body
		if (
			open &&
			shownSub.current !== sub &&
			document.activeElement === document.body
		)
			enter();
		shownSub.current = sub;
	}, [sub]);
	const onMenuKey = (e: ReactKeyboardEvent<HTMLDivElement>) => {
		if (!open || asSheet || isImeKeyEvent(e.nativeEvent)) return;
		const at = e.target as HTMLElement;
		if (at.matches("input, textarea")) return;
		const key = at.closest<HTMLElement>("[data-menu-key]")?.dataset.menuKey;
		if (
			e.key === "ArrowRight" &&
			!sub &&
			items.find((i) => i.key === key)?.children
		)
			setSub(key ?? null);
		else if (e.key === "ArrowLeft" && sub) setSub(null);
		else {
			// 有一排格子时左右键也要能走
			moveFocus(e, e.currentTarget, MENU_ITEMS, !panel);
			return;
		}
		e.preventDefault();
		e.stopPropagation();
	};
	const list = sub ? (items.find((i) => i.key === sub)?.children ?? []) : items;
	const subNote = sub ? items.find((i) => i.key === sub)?.note : undefined;
	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 只接住触发钮与菜单项冒上来的方向键
		<div ref={ref} className={`relative ${className}`} onKeyDown={onMenuKey}>
			{trigger({
				onClick: () => {
					setAsSheet(sheet !== undefined && isPhone());
					setOpen((v) => !v);
					setSub(null);
				},
				"aria-expanded": open,
				"aria-haspopup": "menu",
			})}
			{open && asSheet && sheet && (
				<MenuSheet
					items={items}
					spec={sheet()}
					onClose={() => setOpen(false)}
				/>
			)}
			{open && !asSheet && (
				<Floating
					role="menu"
					side={side}
					align={align === "right" ? "end" : "start"}
					className={
						panel
							? "w-66 max-w-[calc(100vw-16px)]"
							: menuWidth(list, "min-w-52")
					}
					bodyClassName={panel ? "p-1.5" : "p-1"}
					// 有多高的地方就放多高：项目多的菜单不必在一小格里滚动
					maxHeight={640}
				>
					{panel?.(() => {
						setOpen(false);
						focusMenuTrigger(ref.current);
					})}
					{header && !sub && (
						// 冒泡阶段收尾：头部按钮自己的 onClick（如打开对话框）先执行，再关菜单、把焦点还给触发钮
						// biome-ignore lint/a11y/useKeyWithClickEvents: 只是接住内部按钮或链接冒上来的 click（键盘激活同样派发 click）
						// biome-ignore lint/a11y/noStaticElementInteractions: 同上，容器本身不可交互
						<div
							className="mb-1 border-border border-b pb-1"
							onClick={(e) => {
								if (!(e.target as Element).closest("button, a[href]")) return;
								setOpen(false);
								focusMenuTrigger(ref.current);
							}}
						>
							{header}
						</div>
					)}
					{sub && (
						<button
							type="button"
							className="focus-inset-ring flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-faint text-xs hover:bg-hover pointer-coarse:min-h-11"
							onClick={() => setSub(null)}
						>
							<Icon name="back" size={13} />
							{items.find((i) => i.key === sub)?.label}
						</button>
					)}
					{sub && subNote !== undefined && <MenuNote>{subNote}</MenuNote>}
					{menuSections(list, (i) => i.section).map((seg) => (
						<MenuSection key={seg.rows[0]?.row.key} label={seg.section}>
							{seg.rows.map(({ row: item }) => (
								<Fragment key={item.key}>
									{item.divider && (
										<hr className="mx-2 my-1 border-border/70 border-t" />
									)}
									<button
										type="button"
										data-menu-key={item.key}
										{...item.attrs}
										{...(item.checked === undefined
											? { role: "menuitem" }
											: {
													role: "menuitemradio",
													"aria-checked": item.checked,
												})}
										disabled={item.disabled}
										title={item.title}
										className={`focus-inset-ring flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-hover disabled:opacity-40 pointer-coarse:min-h-11 ${item.danger ? "text-err" : "text-fg"} ${item.checked ? "font-medium" : ""}`}
										onClick={() => {
											if (item.children) {
												setSub(item.key);
												return;
											}
											setOpen(false);
											focusMenuTrigger(ref.current);
											item.onSelect?.();
										}}
									>
										{item.card !== undefined ? (
											item.card
										) : (
											<>
												{item.leading ? (
													// 前置图形只是装饰（如思考级别圆圈自带 role=img），菜单项的名字就是文案
													<span
														aria-hidden
														className={`inline-flex w-[14px] shrink-0 justify-center ${item.danger ? "" : "text-muted"}`}
													>
														{item.leading}
													</span>
												) : (
													item.icon && (
														<Icon
															name={item.icon}
															size={14}
															className={`shrink-0 ${item.danger ? "" : "text-muted"}`}
														/>
													)
												)}
												<span className="min-w-0 flex-1 truncate">
													{item.label}
												</span>
											</>
										)}
										{/* 勾跟在文字后、行尾提示前：占的是文字区的余量，提示与箭头不被挤开 */}
										{item.checked && (
											<Icon
												name="check"
												size={13}
												weight="bold"
												className="shrink-0 text-fg"
											/>
										)}
										{item.hint && (
											<span className="text-faint text-xs">{item.hint}</span>
										)}
										{item.children && (
											<Icon
												name="chevronRight"
												size={13}
												className="text-faint"
											/>
										)}
									</button>
								</Fragment>
							))}
						</MenuSection>
					))}
					{footer && !sub && (
						<div className="mt-1 border-border border-t pt-1">{footer}</div>
					)}
				</Floating>
			)}
		</div>
	);
}

/**
 * 输入框（D）：圆角 12、半透明底 + 细外缘；聚焦「提亮浮起」——底色变实、外缘加深、上浮 1px，不加主题色，
 * 只有光标是主题色（令牌 `--field*`、`--sh-field*`，见 index.css）。强制色模式下补系统高亮轮廓。
 * 宽度缺省占满（`.field-w`），调用方给了 `w-*` 就按给的；`aria-invalid` 时外缘变红。
 * 下拉的触发钮没有光标可认，键盘聚焦时另用全局焦点环，所以不带 `outline-none`。
 */
const FIELD_BOX =
	"field-w rounded-md bg-[var(--field)] px-3 text-sm text-fg shadow-[var(--sh-field)] transition-[background-color,box-shadow,translate] duration-150 focus:-translate-y-px focus:bg-[var(--field-focus)] focus:shadow-[var(--sh-field-focus)] disabled:opacity-60 motion-reduce:focus:translate-y-0 aria-invalid:shadow-[var(--sh-field-bad)]";
export const FIELD = `${FIELD_BOX} caret-[var(--brand)] outline-none placeholder:text-faint forced-colors:focus-visible:outline-2 forced-colors:focus-visible:outline-solid forced-colors:focus-visible:outline-offset-1 forced-colors:focus-visible:outline-[Highlight]`;

export function TextInput(
	props: InputHTMLAttributes<HTMLInputElement> & {
		ref?: Ref<HTMLInputElement>;
	},
) {
	return (
		<input
			{...props}
			className={`${FIELD} py-1.5 leading-5 ${props.className ?? ""}`}
		/>
	);
}

/** 多行输入；默认等宽字体（配置 / 代码类内容），`mono={false}` 用正文字体（提示词等自然语言）。 */
export function TextArea({
	mono = true,
	className = "",
	...props
}: TextareaHTMLAttributes<HTMLTextAreaElement> & {
	mono?: boolean;
	ref?: Ref<HTMLTextAreaElement>;
}) {
	return (
		<textarea
			{...props}
			className={`${FIELD} py-2 ${mono ? "font-mono" : ""} ${className}`}
		/>
	);
}

export interface SelectOption<T extends string> {
	value: T;
	label: string;
	/** 选项右侧的次要说明（如英文名的中文） */
	hint?: string;
	disabled?: boolean;
}

/**
 * 下拉选择（D）。鼠标 / 键盘：combobox 触发钮 + 毛玻璃 listbox（`Floating`），焦点始终留在触发钮上（aria-activedescendant）；
 * 关闭时 ↓ ↑ Enter Space 打开，打开时 ↑ ↓ Home End 移动、首字母跳转、Enter / Space 选中，
 * Esc 关闭不改值（不冒泡到外层对话框），Tab 关闭并照常前进，点外面关闭。粗指针（触屏）用原生 select。
 * 可读名称三选一：外层 `<label>` 包住、`aria-labelledby`（FormField 给出）、`aria-label`。
 * `className` 加在外包上，缺省占满一行；`value` 不在选项里时显示 `placeholder`。
 * `size="sm"`：工具条里的紧凑款（高 28、12px 字）。
 */
export function Select<T extends string>({
	value,
	options,
	onChange,
	placeholder,
	disabled,
	size = "md",
	className = "w-full",
	id,
	...aria
}: {
	value: T | "";
	options: readonly SelectOption<T>[];
	onChange: (v: T) => void;
	placeholder?: string;
	disabled?: boolean;
	size?: "sm" | "md";
	className?: string;
	id?: string;
	"aria-label"?: string;
	"aria-labelledby"?: string;
	"aria-describedby"?: string;
	"aria-invalid"?: boolean;
}): ReactNode {
	// FIELD 自带 13.5px 字号：紧凑款用 `!` 压过它
	const box = size === "sm" ? "h-7 text-xs!" : "h-8";
	const coarse = useCoarsePointer();
	const [open, setOpen] = useState(false);
	const [active, setActive] = useState(0);
	const wrapRef = useRef<HTMLDivElement>(null);
	const ownId = useId();
	const buttonId = id ?? `${ownId}-b`;
	const listId = `${ownId}-l`;
	const selected = options.findIndex((o) => o.value === value);

	useEffect(() => {
		if (!open) return;
		const onDown = (e: MouseEvent) => {
			if (
				!wrapRef.current?.contains(e.target as Node) &&
				!onToastClose(e.target)
			)
				setOpen(false);
		};
		document.addEventListener("mousedown", onDown);
		return () => document.removeEventListener("mousedown", onDown);
	}, [open]);

	if (coarse)
		return (
			<span className={`relative flex min-w-0 ${className}`}>
				<select
					{...aria}
					id={buttonId}
					disabled={disabled}
					value={value}
					onChange={(e) => onChange(e.target.value as T)}
					className={`${box} appearance-none pr-9 ${FIELD_BOX}`}
				>
					{selected < 0 && (
						<option value="" disabled>
							{placeholder ?? ""}
						</option>
					)}
					{options.map((o) => (
						<option key={o.value} value={o.value} disabled={o.disabled}>
							{o.label}
						</option>
					))}
				</select>
				<Icon
					name="caretUpDown"
					size={13}
					className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-faint"
				/>
			</span>
		);

	const show = () => {
		setActive(Math.max(selected, 0));
		setOpen(true);
	};
	const choose = (i: number) => {
		const o = options[i];
		if (!o || o.disabled) return;
		onChange(o.value);
		setOpen(false);
	};
	const move = (i: number) => setActive((i + options.length) % options.length);

	const onKeyDown = (e: ReactKeyboardEvent<HTMLButtonElement>) => {
		if (!open) {
			if (["ArrowDown", "ArrowUp", "Enter", " "].includes(e.key)) {
				e.preventDefault();
				show();
			}
			return;
		}
		switch (e.key) {
			case "ArrowDown":
				e.preventDefault();
				move(active + 1);
				return;
			case "ArrowUp":
				e.preventDefault();
				move(active - 1);
				return;
			case "Home":
				e.preventDefault();
				move(0);
				return;
			case "End":
				e.preventDefault();
				move(options.length - 1);
				return;
			case "Enter":
			case " ":
				e.preventDefault();
				choose(active);
				return;
			case "Escape":
				// 只关列表：不让外层对话框的 Esc 一起关掉
				e.preventDefault();
				e.stopPropagation();
				setOpen(false);
				return;
			case "Tab":
				setOpen(false);
				return;
		}
		if (e.key.length === 1 && !e.nativeEvent.isComposing) {
			const k = e.key.toLowerCase();
			for (let s = 1; s <= options.length; s++) {
				const i = (active + s) % options.length;
				if (options[i]?.label.toLowerCase().startsWith(k)) {
					setActive(i);
					return;
				}
			}
		}
	};

	const labelledBy = aria["aria-labelledby"];
	return (
		<div ref={wrapRef} className={`relative min-w-0 ${className}`}>
			<button
				type="button"
				role="combobox"
				aria-haspopup="listbox"
				aria-expanded={open}
				aria-controls={listId}
				aria-activedescendant={open ? `${listId}-${active}` : undefined}
				{...aria}
				// 读出「标题 + 当前值」：标题之后再引用触发钮自己
				aria-labelledby={labelledBy ? `${labelledBy} ${buttonId}` : undefined}
				id={buttonId}
				disabled={disabled}
				onClick={() => (open ? setOpen(false) : show())}
				onKeyDown={onKeyDown}
				className={`flex ${box} cursor-pointer items-center justify-between gap-2 text-left disabled:cursor-default aria-expanded:-translate-y-px aria-expanded:bg-[var(--field-focus)] aria-expanded:shadow-[var(--sh-field-focus)] ${FIELD_BOX}`}
			>
				<span
					className={`min-w-0 truncate ${selected < 0 ? "text-faint" : ""}`}
				>
					{options[selected]?.label ?? placeholder}
				</span>
				<Icon name="caretUpDown" size={13} className="shrink-0 text-faint" />
			</button>
			{open && (
				<Floating
					id={listId}
					role="listbox"
					aria-labelledby={labelledBy}
					aria-label={aria["aria-label"]}
					side="bottom"
					align="stretch"
					gap={4}
					bodyClassName="p-1"
				>
					{options.map((o, i) => (
						// 焦点留在触发钮上（aria-activedescendant），选项不进 Tab 序列
						<button
							key={o.value}
							type="button"
							tabIndex={-1}
							id={`${listId}-${i}`}
							role="option"
							aria-selected={i === selected}
							aria-disabled={o.disabled}
							onMouseMove={() => setActive(i)}
							onMouseDown={(e) => e.preventDefault()}
							onClick={() => choose(i)}
							className={`flex h-[30px] w-full cursor-default items-center gap-2 rounded-sm px-2.5 text-left text-sm ${o.disabled ? "text-faint" : "text-fg"} ${i === active ? "bg-hover" : ""}`}
						>
							<span className="min-w-0 flex-1 truncate">{o.label}</span>
							{o.hint && <span className="text-muted text-xs">{o.hint}</span>}
							<Icon
								name="check"
								size={13}
								weight="bold"
								className={`shrink-0 text-fg ${i === selected ? "" : "invisible"}`}
							/>
						</button>
					))}
				</Floating>
			)}
		</div>
	);
}

/** 字段填错的原因：固定在控件正下方（`Field`、`FormField` 的 `error`）。 */
export function FieldError({
	id,
	children,
}: {
	id?: string;
	children: ReactNode;
}): ReactNode {
	return (
		<span
			id={id}
			role="alert"
			className="flex items-start gap-1 text-err text-xs"
		>
			<Icon name="alert" size={12} aria-hidden className="mt-0.5 shrink-0" />
			<span className="min-w-0 break-words">{children}</span>
		</span>
	);
}

/** 字段（L2）：标题 13/550 正文色，说明在控件下方（12、faint）。整块是 label，点标题即聚焦控件。 */
export function Field({
	label,
	hint,
	error,
	children,
}: {
	label: ReactNode;
	hint?: ReactNode;
	/** 这一项填错的原因：显示在控件下方、占说明的位置；控件自己给 `aria-invalid` 变红边 */
	error?: ReactNode;
	children: ReactNode;
}) {
	return (
		// biome-ignore lint/a11y/noLabelWithoutControl: 控件以 children 传入
		<label className="flex flex-col gap-[7px]">
			<span className="font-[550] text-[13px] text-fg">{label}</span>
			{children}
			{error ? (
				<FieldError>{error}</FieldError>
			) : (
				hint && <span className="text-faint text-xs">{hint}</span>
			)}
		</label>
	);
}

/**
 * 开关：原生 checkbox + `role=switch`，外观在 `index.css` 的 `.switch`（宽滑块，主人 2026-12-27 选定的「丙」）。
 * `hideLabel`：行标题已在视觉上说明时，文案只给读屏。
 * `busy`：上一次改动还在保存。这时点了不算，焦点留在原处；几个开关共用一个保存状态时，只有刚拨的那个转圈。
 */
export function Toggle({
	checked,
	onChange,
	label,
	hideLabel = false,
	disabled,
	busy = false,
}: {
	checked: boolean;
	onChange: (v: boolean) => void;
	label: ReactNode;
	hideLabel?: boolean;
	disabled?: boolean;
	busy?: boolean;
}) {
	const [asked, setAsked] = useState(false);
	useEffect(() => {
		if (!busy) setAsked(false);
	}, [busy]);
	return (
		// relative：藏着的输入框留在开关里，不然 Tab 到它时，外层裁剪的容器会连页头一起被推走
		<label className="tap relative inline-flex shrink-0 cursor-pointer items-center gap-2 text-sm has-disabled:cursor-default has-aria-disabled:cursor-default">
			<input
				type="checkbox"
				role="switch"
				aria-checked={checked}
				aria-disabled={busy || undefined}
				aria-busy={busy || undefined}
				className="peer sr-only"
				checked={checked}
				disabled={disabled}
				onChange={(e) => {
					if (busy) return;
					setAsked(true);
					onChange(e.target.checked);
				}}
			/>
			<span
				aria-hidden
				className="switch"
				data-busy={(busy && asked) || undefined}
			/>
			<span className={hideLabel ? "sr-only" : ""}>{label}</span>
		</label>
	);
}

/** 合并内部 ref 与调用方传入的 ref。 */
function useMergedRef<T>(outer: Ref<T> | undefined): {
	inner: { current: T | null };
	set: (el: T | null) => void;
} {
	const inner = useRef<T | null>(null);
	const set = useCallback(
		(el: T | null) => {
			inner.current = el;
			if (typeof outer === "function") outer(el);
			else if (outer) outer.current = el;
		},
		[outer],
	);
	return { inner, set };
}

/** 复选框：原生 input（保留 checkbox 语义与 aria-label），外观为方形墨色勾；支持半选态。 */
export function Checkbox({
	indeterminate = false,
	className = "",
	ref,
	...props
}: ComponentProps<"input"> & { indeterminate?: boolean }) {
	const { inner, set } = useMergedRef<HTMLInputElement>(ref);
	// 绘制前同步 DOM 属性：避免先画出非半选态再跳变
	useLayoutEffect(() => {
		if (inner.current) inner.current.indeterminate = indeterminate;
	}, [indeterminate, inner]);
	return (
		<span className={`relative inline-flex h-4 w-4 shrink-0 ${className}`}>
			<input
				{...props}
				ref={set}
				type="checkbox"
				className="tap peer h-4 w-4 cursor-pointer appearance-none rounded border border-control bg-panel transition-colors duration-150 checked:border-ink checked:bg-ink indeterminate:border-ink indeterminate:bg-ink disabled:cursor-default disabled:opacity-50"
			/>
			<Icon
				name="check"
				size={10}
				weight="bold"
				className="pointer-events-none absolute inset-0 m-auto hidden text-ink-fg peer-checked:block peer-indeterminate:hidden"
			/>
			<span className="pointer-events-none absolute inset-0 m-auto hidden h-[1.5px] w-2 rounded-full bg-ink-fg peer-indeterminate:block" />
		</span>
	);
}

/** 单选：原生 input（保留 radio 语义），选中时墨色圆内嵌小圆点。 */
export function Radio({ className = "", ...props }: ComponentProps<"input">) {
	return (
		<span className={`relative inline-flex h-4 w-4 shrink-0 ${className}`}>
			<input
				{...props}
				type="radio"
				className="tap peer h-4 w-4 cursor-pointer appearance-none rounded-full border border-control bg-panel transition-colors duration-150 checked:border-ink checked:bg-ink disabled:cursor-default disabled:opacity-50"
			/>
			<span className="pointer-events-none absolute inset-0 m-auto hidden h-1.5 w-1.5 rounded-full bg-ink-fg peer-checked:block" />
		</span>
	);
}

/**
 * 标签页按钮样式；不带滑块的场合选中再加 `bg-hover`。胶囊形：标签条大多贴着纸面 / 面板的大圆角（32px 左右、内缩 8–10px），
 * 同心的半径比 28px 高的按钮的一半还大，取胶囊才与外角同心（以前的 12px 圆角在角落里显得没处理）。
 * 分段选择器（`bg-inset p-0.5` 槽 + `bg-panel` 滑块）的槽也必须是 `rounded-full`：槽只比滑块高 4px，
 * 圆角小于槽高一半时滑块的胶囊头会和槽的角对不上。
 */
export function tabClass(selected: boolean): string {
	return `relative z-10 inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-xs font-medium transition-colors duration-150 ${selected ? "text-fg" : "text-muted hover:text-fg"}`;
}

/** SVG 迷你曲线；values 为 0..max。横向拉伸铺满容器宽度（描边不随拉伸变粗），下方渐隐填充，颜色取 currentColor。 */
export const Sparkline = memo(function Sparkline({
	values,
	max,
	className = "",
	label,
}: {
	values: readonly number[];
	max?: number;
	className?: string;
	label: string;
}) {
	const fillId = useId();
	const w = 120;
	const h = 24;
	const top = max ?? Math.max(1, ...values);
	const points = values.map((v, i) => {
		const x = values.length > 1 ? (i / (values.length - 1)) * w : w;
		const y = h - (Math.min(v, top) / top) * (h - 2) - 1;
		return `${x.toFixed(1)},${y.toFixed(1)}`;
	});
	return (
		<svg
			viewBox={`0 0 ${w} ${h}`}
			preserveAspectRatio="none"
			className={`block h-6 w-full ${className}`}
			role="img"
			aria-label={label}
		>
			{points.length > 1 && (
				<>
					<defs>
						<linearGradient id={fillId} x1="0" y1="0" x2="0" y2="1">
							<stop offset="0" stopColor="currentColor" stopOpacity={0.28} />
							<stop offset="1" stopColor="currentColor" stopOpacity={0} />
						</linearGradient>
					</defs>
					<polyline
						points={`0,${h} ${points.join(" ")} ${w},${h}`}
						fill={`url(#${fillId})`}
						stroke="none"
					/>
					<polyline
						points={points.join(" ")}
						fill="none"
						stroke="currentColor"
						strokeWidth={1.6}
						strokeLinejoin="round"
						strokeLinecap="round"
						vectorEffect="non-scaling-stroke"
					/>
				</>
			)}
		</svg>
	);
});

function ThreadStateGlyph({
	state,
	size,
}: {
	state: ThreadState;
	size: number;
}): ReactNode {
	switch (state) {
		case "provisioning":
			return <OrbBead state="spawning" size={size} label="" />;
		case "awaiting_input":
			return (
				<Icon
					name="message"
					weight="fill"
					size={size}
					className="text-accent"
				/>
			);
		case "working":
			return (
				<span className="inline-flex text-muted">
					<Spinner size={size - 2} />
				</span>
			);
		case "error":
			return (
				<Icon name="alert" weight="fill" size={size} className="text-err" />
			);
		default:
			return <Icon name="check" size={size} className="text-ghost" />;
	}
}

/**
 * 线程状态的文案：出错且是回合被 agent 崩溃打断（`error.kind = agent_crashed`，issue #9）时说「上一轮异常结束」，
 * 而不是笼统的「出错」。
 */
export function threadStateLabel(
	t: TFunction,
	state: ThreadState,
	error?: Pick<Schemas["ThreadError"], "kind">,
	review?: Review,
): string {
	return state === "error" && error?.kind === "agent_crashed"
		? t("threadState.agentCrashed")
		: (reviewStateLabel(t, state, review) ??
				t(`threadState.${shownState(state, review)}`));
}

export function ThreadStateIcon({
	state,
	size = 14,
	work,
	error,
	review,
}: {
	state: ThreadState;
	size?: number;
	/** 线程各仓库的推送状态（主仓库与关联仓库）：空闲且工作还没推送（或正在核对）时，淡色对钩换成上传图标 */
	work?: WorkRepos;
	/** 线程的 `error`：出错的原因是 agent 崩溃时提示文案换成「上一轮异常结束」 */
	error?: Pick<Schemas["ThreadError"], "kind">;
	/** 换人查走到哪一步：没走完时空闲的线程不打勾 */
	review?: Review;
}) {
	const { t } = useTranslation();
	const label = threadStateLabel(t, state, error, review);
	const alert = work ? workAlert(state, work) : null;
	// 槽宽固定为 size：工作中的转圈比其它字形小 2px，状态切换时后面的标题不能跟着挪动
	if (alert && work) {
		const text = `${label} · ${workStateDetails(t, work)}`;
		return (
			<span
				role="img"
				aria-label={text}
				title={text}
				data-work={alert}
				className="inline-flex shrink-0 items-center justify-center"
				style={{ width: size }}
			>
				<Icon
					name="upload"
					size={size}
					aria-hidden
					className={alert === "push" ? "text-warn" : "text-faint"}
				/>
			</span>
		);
	}
	return (
		<span
			className="inline-flex shrink-0 items-center justify-center"
			style={{ width: size }}
			title={label}
		>
			<ThreadStateGlyph state={shownState(state, review)} size={size} />
		</span>
	);
}

export function EmptyState({
	icon,
	title,
	children,
	action,
	tone = "neutral",
}: {
	icon: IconName;
	title: ReactNode;
	children?: ReactNode;
	/** 说明下面的一个动作 */
	action?: ReactNode;
	tone?: "neutral" | "err";
}) {
	return (
		<div className="flex flex-col items-center justify-center gap-2 px-6 py-12 text-center text-muted">
			<span
				className={`grid h-11 w-11 place-items-center rounded-full ${tone === "err" ? "bg-err/10 text-err" : "bg-inset text-faint"}`}
			>
				<Icon name={icon} size={20} />
			</span>
			<div className="font-medium text-fg text-sm">{title}</div>
			{children && <div className="max-w-sm text-sm">{children}</div>}
			{action && <div className="mt-1.5">{action}</div>}
		</div>
	);
}

/** 有专门提示文案的错误码（REST `{code}` 与 omp 命令失败码）。 */
const FRIENDLY_CODES = [
	// 保存的密钥读不出来，分享、导出、发布先停下；message 是原因
	"secrets_unreadable",
	"rate_limited",
	"unauthorized",
	"forbidden",
	"managed_by_oryn",
	"use_oryn_fork",
	"queue_full",
	// 输入框草稿同步：同一版草稿已在另一台设备发出
	"draft_already_sent",
	// 这一版由本机发过、但确认不了有没有送达：内容留在输入框里
	"draft_send_unconfirmed",
	// 旁问已经转给主任务或退回过，不能再改成引导
	"aside_handled",
	// 没有送达或无法确认：内容在输入框上方
	"send_returned",
	"send_not_received",
	"send_unconfirmed",
	// 提问的作答没有交到 agent
	"answer_undelivered",
	"answer_unconfirmed",
	// 打过码的原图，主人还没恢复（T28）
	"attachment_withheld",
	"orb_unavailable",
	"orb_not_ready",
	"orbd_unreachable",
	"no_orb",
	"agent_unavailable",
	"archived",
	"space_not_found",
	"disconnected",
	"timeout",
	"invalid_frame",
	"orbd_bad_response",
	"orbd_timeout",
	"orbd_outdated",
	"offline_incomplete",
	// 浏览器 Profile（M8）
	"profile_not_found",
	"copy_unreadable",
	// 选着的角色在别处删掉了
	"character_gone",
	// 应用 orb 里改过的配置：预览或应用之后又有人改过、选中的有密钥
	"config_changed",
	"config_changed_since",
	"config_has_secret",
	"kept_content_missing",
	"agent_working",
	"keep_files_changed",
	"keep_path_blocked",
	"kept_not_saved",
	"copy_not_maskable",
	"secrets_unavailable",
	"secret_unreadable",
	"profile_in_use",
	"profile_name_taken",
	"profile_limit",
	"no_profile",
	"profile_readonly",
	"profile_too_large",
	"profile_save_failed",
	// 浏览器出口代理（M36）
	"proxy_not_found",
	"proxy_name_taken",
	"proxy_limit",
	"proxy_in_use",
	// 定时与协调（M9）
	"schedule_busy",
	"thread_archived",
	"space_thread",
	"coordinator_restricted",
	"invalid_target",
	// runner（M11b）；worktree_failed / worktree_dirty 不在此列：它们的消息是 git 的原文，要原样显示
	"runner_offline",
	"runner_unsupported",
	"dir_not_served",
	"thread_required",
	// 中央 agent 配置（M12.2）
	"omfg_in_progress",
	// Boxes（M23）
	"box_not_found",
	"app_not_found",
	"release_not_found",
	"deploy_not_found",
	"box_exists",
	"box_limit",
	"box_stopped",
	"orb_lost",
	"box_not_ready",
	"box_unsupported",
	"orb_is_box",
	"app_exists_elsewhere",
	"app_repo_mismatch",
	"app_not_deployed",
	"app_limit",
	"deploy_in_progress",
	"box_changes",
	"app_unavailable",
	// Passkey 与密码登录管理（设置→账户）
	"reauth_required",
	"last_passkey",
	"last_login_method",
	"reauth_failed",
	"passkey_reauth_failed",
	"passkey_cloned",
	// 登录、初始化与恢复没通过（`unauthorized` 只说已有的会话失效）
	"bad_credentials",
	"bad_recovery_code",
	"setup_token_invalid",
	"recovery_session_expired",
	"not_initialized",
	"already_initialized",
	"passkey_login_failed",
	// 浏览器拒绝了 Passkey（`lib/webauthn.ts`）
	"passkey_cancelled",
	"passkey_registered",
	"passkey_blocked",
	// orb 热换（M37）
	"orb_swapping",
	"swap_unsupported",
	"swap_cross_provider",
	"swap_same_type",
	"swap_fork_pending",
	"swap_not_cancellable",
	"swap_no_rollback",
	// 访问令牌（M38）
	"token_limit",
	// PR 详情（T24）
	"github_forbidden",
	"check_outdated",
	"log_unavailable",
	"log_too_large",
	// 工作区回收与恢复（M39）
	"workspace_saved",
	"workspace_restoring",
	// Bot 导入导出（M47）
	"import_in_progress",
	"bot_memory_unavailable",
	"question_answered",
	"github_repo_unavailable",
	"github_org_restricted",
	"github_sso_required",
	"question_dismissed",
	"question_withdrawn",
	"question_expired",
	"question_closed",
	// 旧 Core 不执行 /loop 的条件
	"loop_condition_unsupported",
] as const;

type FriendlyCode = (typeof FRIENDLY_CODES)[number];

function friendlyCode(error: unknown): FriendlyCode | null {
	if (
		!(error instanceof Error) ||
		!("code" in error) ||
		typeof error.code !== "string"
	)
		return null;
	const code = error.code;
	return (FRIENDLY_CODES as readonly string[]).includes(code)
		? (code as FriendlyCode)
		: null;
}

/** 控制面拦下受管命令时的原文：`<命令> is managed by Oryn`（命令是 RPC 类型或斜杠命令，如 `/session delete`）。 */
const MANAGED_RE = /^(.+?) is managed by Oryn\b/;

/**
 * 有专门文案的错误码在这里给出一句话；没有的返回 null。
 * managed_by_oryn 点名被拦的命令并保留服务端原文（同一错误码覆盖 /move、/session delete、switch_session 等，笼统一句说不清）。
 */
function friendlyText(error: unknown, t: TFunction): string | null {
	const code = friendlyCode(error);
	if (
		code === "rate_limited" &&
		error instanceof ApiError &&
		error.retryAfter
	) {
		return t("errors.rate_limited_after", { s: error.retryAfter });
	}
	if (code === "managed_by_oryn" && error instanceof Error) {
		const raw = error.message.trim();
		const name = MANAGED_RE.exec(raw)?.[1];
		if (name) return t("errors.managed_by_oryn_named", { name, raw });
		// 没有原文时 OmpCommandError 的 message 退成错误码本身，不重复显示
		if (raw && raw !== code) return t("errors.managed_by_oryn_raw", { raw });
	}
	if (code === "secrets_unreadable" && error instanceof Error)
		return t("errors.secrets_unreadable", { reason: error.message });
	return code ? t(`errors.${code}`) : null;
}

/**
 * 把错误说成「出了什么事、能怎么办」的一句话，用界面当前的语言；原始报错另给 `detail`，由界面收在「详细信息」里。
 * 依次取：有专门文案的错误码；归得出类的失败（断网、超时、服务器忙……）；本来就用界面语言写好的说明；都不是时说操作没有完成。
 */
export function explainError(
	error: unknown,
	t: TFunction,
): { text: string; detail?: string } {
	const friendly = friendlyText(error, t);
	if (friendly) return { text: friendly };
	const { failure, detail, readable } = diagnoseFailure(error, i18n.language);
	if (readable) return { text: detail };
	return { text: t(`errors.failure.${failure}`), detail: detail || undefined };
}

/** 归类后仍说不清具体原因的失败：没有「详细信息」可放时要带上原文。 */
const VAGUE: ReadonlySet<Failure> = new Set([
	"unknown",
	"rejected",
	"conflict",
	"orbCreate",
]);

/**
 * 错误的一句话文案，给提示条、句子里的「原因」等放不下「详细信息」的地方；说不清原因时把原始报错附在括号里，不丢掉。
 * 能放一整行时用 `ErrorText`，读取失败用 `LoadError`。
 */
export function describeError(error: unknown, t: TFunction): string {
	const { text, detail } = explainError(error, t);
	return detail && VAGUE.has(diagnoseFailure(error, i18n.language).failure)
		? t("errors.withDetail", { text, detail })
		: text;
}

/** 收起的原始报错，点「详细信息」展开。 */
export function ErrorDetail({ children }: { children: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<details className="mt-0.5 text-faint text-xs">
			<summary className="w-fit cursor-pointer select-none hover:text-muted">
				{t("actionError.detail")}
			</summary>
			<code className="mt-0.5 block max-h-40 overflow-y-auto whitespace-pre-wrap break-all font-mono">
				{children}
			</code>
		</details>
	);
}

/** 操作失败：原因与下一步，原始报错收在「详细信息」里。读取失败用 `LoadError`（带重试）。 */
export function ErrorText({ error }: { error: unknown }) {
	const { t } = useTranslation();
	if (!error) return null;
	const { text, detail } = explainError(error, t);
	return (
		<div
			role="alert"
			className="flex min-w-0 items-start gap-1.5 text-err text-sm"
		>
			<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
			<div className="min-w-0 flex-1">
				<p className="break-words">{text}</p>
				{detail && <ErrorDetail>{detail}</ErrorDetail>}
			</div>
		</div>
	);
}
