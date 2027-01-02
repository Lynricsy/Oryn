/**
 * 手机（compact）对话类页面共用的页头骨架：不是一整条栏，而是浮在内容上的三件玻璃——左侧栏圆钮、中间两行标题胶囊（标题 + 一行状态）、
 * 右边由调用方给的圆钮（`trailing`）。线程、Bot 旁支对话、子 agent、Space、Bot 房间都用它，尺寸、边距、字号只写在这里。
 * 点标题胶囊打开标题菜单（`TitleMenu`）：宫格、带说明的状态行、其余分组。打开时页头下方铺一层遮罩，胶囊留在遮罩之上；
 * 点遮罩、按 Esc 或选中一项后关闭，焦点回到标题胶囊。
 *
 * iOS 26+ 的 App 里侧栏钮、标题胶囊与菜单由原生 Liquid Glass 接管（lib/native-header.ts）：每次渲染把矩形、内容与菜单树登记成声明式
 * spec（菜单项 id 是路径，如 `color/red`），原生点击回传 id，这里在**最新**的菜单项里找回调执行。原生显示稳了网页两件换成透明
 * （仍可命中：遮挡探测靠它们）。同一页挂着两份页头时（Space 的两个视图），只有 `NativeHeaderContext` 为真的那份登记。
 */

import {
	type KeyboardEvent,
	type ReactNode,
	useContext,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import type { NativeIcon, NativeMark, NativeSeg } from "../../lib/host";
import { isPhone } from "../../lib/landscape";
import {
	avatarHex,
	findMenuItem,
	isDark,
	NativeHeaderContext,
	nativeItems,
	SF_ICON,
	useHeaderCover,
	useHeaderTheme,
	useNativeHeaderActive,
	useNativeHeaderAvailable,
	useNativeHeaderPart,
	useNativeHeroAvailable,
	useSlotFrame,
} from "../../lib/native-header";
import { glyphTile } from "../../lib/nerd-mask";
import { usePresence } from "../../lib/presence";
import { moveFocus } from "../../lib/roving";
import { uiStore, useUi } from "../../state/ui";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { firstGrapheme, nameHue } from "../ui/data";
import {
	GLASS_PILL,
	GLASS_PILL_BTN,
	ROUND_GLASS,
	ROUND_GLASS_HIDDEN,
} from "../ui/glass";
import { Icon, type IconName } from "../ui/icons";
import { MenuSheet } from "../ui/MenuSheet";
import type { PanelSpec } from "../ui/menu-panel";
import type { MenuItem } from "../ui/primitives";

/** 标题菜单开合的过渡时长（ms）。 */
const MENU_MS = 160;

/** 标题菜单里带说明的一行（状态行的第二行是当前状态）。 */
export type Row = MenuItem & { sub?: ReactNode };

/** 页头右边的一枚图标钮：给 `to` 的是链接，否则点了走 `onSelect`。 */
export interface HeaderTool {
	id: string;
	icon: IconName;
	label: string;
	to?: string;
	onSelect?: () => void;
	/** 悬停说明，缺省同 `label` */
	title?: string;
	/** 图标右上角的底色数字（只在网页画，读屏名里要写全） */
	note?: string;
	attrs?: { [key: `data-${string}`]: string };
}

/** 原生页头的胶囊内容，与网页的 `glyph` / `meta` 一一对应。 */
export interface CompactHeaderNative {
	icon?: NativeIcon;
	meta: NativeSeg[];
	marks?: NativeMark[];
}

/** 原生胶囊第二行里的 Space / 项目一段，对应网页的 `ProjectBadge` + 名字；`mask` 是图标的 `useNerdMask`。 */
export function badgeSeg(
	{ name, icon }: { name: string; icon?: string },
	mask: string | null,
	dark: boolean,
): NativeSeg {
	const colors = avatarHex(nameHue(name), dark);
	const initial = { glyph: firstGrapheme(name), ...colors };
	return {
		text: name,
		icon: icon ? (glyphTile(icon, mask, colors) ?? initial) : initial,
	};
}

export function CompactHeader({
	id,
	testId,
	titleTestId,
	metaTestId,
	safeTop = 0,
	veil,
	visible = true,
	title,
	glyph,
	meta = [],
	error,
	quick = [],
	status = [],
	groups = [],
	panel,
	native: nativeContent,
	tools = [],
	trailing,
	back,
	children,
}: {
	/** 页头说的是哪个对象（线程、Space…的 id）：换了就收起标题菜单 */
	id: string;
	testId: string;
	titleTestId: string;
	metaTestId?: string;
	/**
	 * 页面铺到状态栏下面时的顶部安全区（px）：页头往下推这么多；此时纱只盖这一带（再 12px 渐隐）：胶囊本身是玻璃，
	 * 胶囊下面的内容保持清楚，从灵动岛附近才开始渐进模糊。
	 */
	safeTop?: number;
	/** 渐进模糊纱的高度（px） */
	veil: number;
	/** 页头所在的一层是否看得见；为假时原生页头当帧让位 */
	visible?: boolean;
	/** 不给时（内容还没到）只有两侧的圆钮 */
	title?: string;
	/** 标题前的小图标（16px） */
	glyph?: ReactNode;
	/** 第二行的各段，段间自动加「·」 */
	meta?: ReactNode[];
	/** 操作失败的说明，占用第二行 */
	error?: string;
	/** 标题菜单顶部的宫格（三项，或不要宫格） */
	quick?: MenuItem[];
	status?: Row[];
	groups?: MenuItem[][];
	/** 手机上点标题不展开标题菜单，改成浮起来的操作面板（项目仍是上面那几组） */
	panel?: () => PanelSpec;
	/** 原生页头的内容；`theme` 为 null 时调色板还没读到 */
	native?: (env: {
		dark: boolean;
		theme: ReturnType<typeof useHeaderTheme>;
	}) => CompactHeaderNative;
	/** 右边的图标钮：一枚是圆钮，几枚合成一块玻璃胶囊；iOS 上交给原生的工具胶囊画 */
	tools?: HeaderTool[];
	/** 右边要自己画的钮（线程的视图菜单、Bot 头像），自己登记原生页头 */
	trailing?: ReactNode;
	/** 左钮是返回而不是侧栏开关（从列表进来的详情页、线程的各个面板） */
	back?: { label: string; onSelect: () => void };
	/** 随页头挂载的对话框 */
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	// 页头在切对象（返回 / 前进）时被复用：标题菜单是上一个的，立刻收起（渲染期重置，不留一帧旧菜单）
	const [menuFor, setMenuFor] = useState(id);
	if (menuFor !== id) {
		setMenuFor(id);
		setOpen(false);
	}
	const [asPanel, setAsPanel] = useState(false);
	const menu = usePresence(open && !asPanel, MENU_MS);
	const headerRef = useRef<HTMLElement>(null);
	const leadRef = useRef<HTMLButtonElement>(null);
	const capsuleRef = useRef<HTMLButtonElement>(null);
	const probeRef = useRef<HTMLSpanElement>(null);
	const registers = useContext(NativeHeaderContext);
	const nativeOn = useNativeHeaderAvailable() && registers;
	const native = useNativeHeaderActive() && registers;
	const theme = useHeaderTheme(probeRef, nativeOn);
	const leadFrame = useSlotFrame(leadRef, nativeOn);
	const titleFrame = useSlotFrame(capsuleRef, nativeOn);
	const navigate = useNavigate();
	const toolsRef = useRef<HTMLDivElement>(null);
	// 旧壳不收工具胶囊：右边的钮仍由网页画
	const toolsOn = useNativeHeroAvailable() && registers && tools.length > 0;
	const toolsFrame = useSlotFrame(toolsRef, toolsOn);
	const toolsNative = native && toolsOn;
	const solo = tools.length === 1;
	// 不登记的那份不探测遮挡：它看不见，探测会把原生页头误判成被盖住
	useHeaderCover(
		headerRef,
		visible || !registers,
		useUi((s) => !registers || (nativeOn && s.sidebarOpen)),
	);

	// 原生回传的 id 在本次渲染的菜单项里按路径找（渲染期更新）：不缓存旧闭包，上一个对象的回调不会被执行
	const latestMenu = useRef({ quick, status, groups });
	latestMenu.current = { quick, status, groups };
	const onNativeSelect = (itemId: string) => {
		const m = latestMenu.current;
		const all: MenuItem[] = [...m.quick, ...m.status, ...m.groups.flat()];
		const item = findMenuItem(all, itemId);
		if (!item || item.disabled || item.children) return;
		// 带 copy 的项由原生直接写了剪贴板
		if (item.native?.copy === undefined) item.onSelect?.();
	};
	useNativeHeaderPart(
		"theme",
		theme && {
			...theme,
			text: { back: t("common.back"), close: t("common.close") },
		},
		registers,
	);
	const leadLabel = back?.label ?? t("nav.sidebar");
	const onLead = back?.onSelect ?? (() => uiStore.getState().toggleSidebar());
	useNativeHeaderPart(
		"lead",
		leadFrame && {
			frame: leadFrame,
			label: leadLabel,
			back: back !== undefined,
			// 有标题时等标题胶囊量好再一起显示；没有标题的页不等
			key: title === undefined ? id : undefined,
			onTap: onLead,
		},
		registers,
	);
	const content =
		titleFrame && nativeContent?.({ dark: theme?.dark ?? isDark(), theme });
	const nativeMeta = content?.meta ?? [];
	useNativeHeaderPart(
		"title",
		titleFrame && title !== undefined
			? {
					frame: titleFrame,
					key: id,
					text: title,
					icon: content?.icon,
					error,
					meta: nativeMeta,
					marks: content?.marks ?? [],
					label: [title, ...nativeMeta.map((s) => s.text)].join(", "),
					menu: {
						label: t("titleMenu.label", { title }),
						// 不压暗：压暗后玻璃折射的只是一片灰，看不出 Liquid Glass（系统菜单同样不压暗）
						dim: false,
						quick: nativeItems(quick),
						status: nativeItems(status),
						groups: groups
							.filter((g) => g.length > 0)
							.map((g) => nativeItems(g)),
					},
					onSelect: onNativeSelect,
				}
			: null,
		registers,
	);

	useNativeHeaderPart(
		"tools",
		toolsFrame && {
			frame: toolsFrame,
			items: tools.map(({ id: toolId, icon, label }) => ({
				id: toolId,
				symbol: SF_ICON[icon] ?? "circle",
				label,
			})),
			onTap: (toolId) => {
				const tool = tools.find((x) => x.id === toolId);
				if (tool?.to) navigate(tool.to);
				else tool?.onSelect?.();
			},
		},
		toolsOn,
	);

	const close = (refocus: boolean) => {
		setOpen(false);
		if (refocus) capsuleRef.current?.focus({ preventScroll: true });
	};

	return (
		<header
			ref={headerRef}
			data-window-drag=""
			data-testid={testId}
			className="veil-host relative isolate flex shrink-0 items-center gap-2 px-3 pb-2"
			style={{ paddingTop: safeTop > 0 ? safeTop : 8 }}
		>
			<div
				aria-hidden
				className="veil"
				data-band={safeTop > 0 ? "" : undefined}
				style={{ height: safeTop > 0 ? safeTop + 8 : veil }}
			>
				<i />
				<i />
				<i />
			</div>
			{/* 原生页头的调色板：读这几个元素的计算颜色（useHeaderTheme） */}
			<span ref={probeRef} hidden>
				<i data-k="accent" className="text-accent-ink" />
				<i data-k="brand" style={{ color: "var(--brand)" }} />
				<i data-k="err" className="text-err" />
				<i data-k="warn" className="text-warn" />
				<i data-k="good" style={{ color: "var(--good)" }} />
				<i data-k="frost" style={{ color: "var(--frost)" }} />
			</span>
			<ChromeLead />
			<button
				ref={leadRef}
				type="button"
				data-native-slot={registers ? "lead" : undefined}
				aria-label={leadLabel}
				title={leadLabel}
				aria-hidden={native || undefined}
				tabIndex={native ? -1 : undefined}
				className={native ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
				data-sidebar-toggle={back ? undefined : ""}
				onClick={onLead}
			>
				<Icon name={back ? "back" : "sidebar"} size={19} />
			</button>
			{menu.mounted && (
				// 遮罩在页头这一层：两侧圆钮一起压暗，标题胶囊（下面的 z-20 一组）留在遮罩之上
				<button
					type="button"
					aria-label={t("common.close")}
					tabIndex={-1}
					onClick={() => close(false)}
					className={`fixed inset-0 z-10 cursor-default bg-scrim backdrop-blur-[2px] transition-opacity duration-150 ${menu.shown ? "opacity-100" : "opacity-0"}`}
				/>
			)}
			{/* 标题胶囊与它的菜单是一组：菜单挂在胶囊正下方、与胶囊等宽 */}
			<div className={`relative min-w-0 flex-1 ${menu.mounted ? "z-20" : ""}`}>
				{title !== undefined && (
					<h1>
						<button
							ref={capsuleRef}
							type="button"
							data-testid={titleTestId}
							data-native-slot={registers ? "title" : undefined}
							aria-haspopup="menu"
							aria-expanded={open}
							{...(native && { "aria-hidden": true, tabIndex: -1 })}
							title={title}
							onClick={() => {
								setAsPanel(panel !== undefined && isPhone());
								setOpen((v) => !v);
							}}
							className={`${native ? "opacity-0" : "glass"} relative flex h-[46px] w-full flex-col items-center justify-center rounded-full px-4 transition-[scale] duration-150 active:scale-[0.98]`}
						>
							<span className="flex max-w-full items-center gap-1.5 font-semibold text-[15px] leading-5 tracking-tight">
								{glyph}
								<span className="min-w-0 truncate">{title}</span>
							</span>
							{error ? (
								<span
									role="alert"
									className="max-w-full truncate text-xs text-err leading-4"
								>
									{error}
								</span>
							) : (
								meta.length > 0 && (
									// 段间的「·」由 ::before 画（第一段之外），各段自己决定能不能被挤窄
									<span
										data-testid={metaTestId}
										className="flex max-w-full items-center gap-1.5 overflow-hidden text-xs text-muted leading-4 [&>*+*]:before:mr-0.5 [&>*+*]:before:text-ghost [&>*+*]:before:content-['·']"
									>
										{meta}
									</span>
								)
							)}
						</button>
					</h1>
				)}
				{open && asPanel && panel && (
					<MenuSheet
						testId="title-menu"
						items={[...quick, ...status, ...groups.flat()]}
						spec={panel()}
						onClose={() => setOpen(false)}
					/>
				)}
				{menu.mounted && title !== undefined && (
					<TitleMenu
						key={id}
						shown={menu.shown}
						label={title}
						quick={quick}
						status={status}
						groups={groups}
						onClose={close}
					/>
				)}
			</div>
			{tools.length > 0 && (
				<div
					ref={toolsRef}
					data-native-slot={toolsOn ? "tools" : undefined}
					aria-hidden={toolsNative || undefined}
					className={
						solo
							? "flex shrink-0"
							: `${toolsNative ? "opacity-0" : "glass"} ${GLASS_PILL}`
					}
				>
					{tools.map((tool) => {
						const props = {
							...tool.attrs,
							"aria-label": tool.label,
							title: tool.title ?? tool.label,
							tabIndex: toolsNative ? -1 : undefined,
							className: !solo
								? GLASS_PILL_BTN
								: toolsNative
									? ROUND_GLASS_HIDDEN
									: ROUND_GLASS,
						};
						const face = (
							<>
								<Icon name={tool.icon} size={solo ? 19 : 20} />
								{tool.note && (
									<span
										aria-hidden
										className="rail-count -top-[3px]! -right-[2px]!"
									>
										{tool.note}
									</span>
								)}
							</>
						);
						return tool.to ? (
							<Link key={tool.id} to={tool.to} {...props}>
								{face}
							</Link>
						) : (
							<button
								key={tool.id}
								type="button"
								onClick={tool.onSelect}
								{...props}
							>
								{face}
							</button>
						);
					})}
				</div>
			)}
			{trailing}
			<ChromeTail />
			{children}
		</header>
	);
}

/** 标题胶囊下的网页标题菜单（宫格、状态块、分组）。 */
function TitleMenu({
	shown,
	label,
	quick,
	status,
	groups,
	onClose,
}: {
	shown: boolean;
	label: string;
	quick: MenuItem[];
	status: Row[];
	groups: MenuItem[][];
	onClose: (refocus: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	// 只存子菜单的 key，每次渲染从最新的菜单项里取（与共享 Menu 一致）：不缓存带回调的旧对象，
	// 线程状态变化后子菜单的 disabled / 回调也跟着最新
	const [sub, setSub] = useState<string | null>(null);
	const page = sub
		? [...quick, ...status, ...groups.flat()].find(
				(i) => i.key === sub && i.children,
			)
		: undefined;
	const panelRef = useRef<HTMLDivElement>(null);

	// 打开 / 换页后焦点给第一项（键盘与读屏从菜单里接着走）
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换页（sub）时重新聚焦
	useEffect(() => {
		if (!shown) return;
		panelRef.current
			?.querySelector<HTMLElement>("[role=menuitem]:not(:disabled)")
			?.focus({ preventScroll: true });
	}, [shown, sub]);

	const choose = (item: Row) => {
		if (item.children) {
			setSub(item.key);
			return;
		}
		// 选中后焦点先回标题胶囊（菜单项随菜单卸载）：随后弹出的对话框、确认框把胶囊记成打开者，关闭后焦点回到这里；
		// 没有对话框的操作（固定、复制链接）失败时错误显示在标题胶囊第二行
		onClose(true);
		item.onSelect?.();
	};
	// 方向键同共享 Menu：上下、Home、End 换行，左右进出子菜单
	const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
		if (e.key === "Escape") {
			if (page) setSub(null);
			else onClose(true);
		} else if (e.key === "ArrowLeft" && page) setSub(null);
		else {
			const key = (e.target as HTMLElement).dataset.menuKey;
			if (
				e.key !== "ArrowRight" ||
				page ||
				![...status, ...groups.flat()].some((i) => i.key === key && i.children)
			) {
				moveFocus(e, e.currentTarget, '[role^="menuitem"]', true);
				return;
			}
			setSub(key ?? null);
		}
		e.preventDefault();
		e.stopPropagation();
	};

	return (
		<div
			ref={panelRef}
			role="menu"
			aria-label={t("titleMenu.label", { title: label })}
			data-testid="title-menu"
			onKeyDown={onKeyDown}
			// 与标题胶囊等宽、挂在它正下方；放不下时滚动。
			// 开合只动位移与缩放、收起时直接隐藏：opacity < 1 会让菜单里的玻璃模糊被截断
			className={`title-menu absolute inset-x-0 top-full z-10 mt-1.5 flex max-h-[calc(100dvh-5.75rem-env(safe-area-inset-top))] origin-top flex-col gap-1.5 overflow-y-auto overscroll-contain rounded-[22px] p-1.5 transition-[scale,translate] duration-150 ease-[var(--ease)] ${shown ? "translate-y-0 scale-100" : "invisible -translate-y-1 scale-95"}`}
		>
			{page ? (
				<>
					<button
						type="button"
						role="menuitem"
						onClick={() => setSub(null)}
						className="flex w-full items-center gap-2 rounded-[12px] px-2.5 py-1.5 text-left text-faint text-xs hover:bg-hover"
					>
						<Icon name="back" size={14} />
						<span className="truncate">{page.label}</span>
					</button>
					{blocks(page.children ?? []).map((group) => (
						<div key={group[0]?.key} className="tm-block">
							{group.map((item) => (
								<MenuRow key={item.key} item={item} onChoose={choose} />
							))}
						</div>
					))}
				</>
			) : (
				<>
					{quick.length > 0 && (
						<div className="grid grid-cols-3 gap-1.5">
							{quick.map((item) => (
								<button
									key={item.key}
									type="button"
									role="menuitem"
									data-menu-key={item.key}
									disabled={item.disabled}
									onClick={() => choose(item)}
									className={`tm-block flex min-h-16 flex-col items-center justify-center gap-1.5 px-1 font-medium text-xs transition-[scale] duration-150 active:scale-96 disabled:opacity-40 ${item.danger ? "text-err" : "text-fg"}`}
								>
									{item.icon && <Icon name={item.icon} size={18} />}
									<span className="max-w-full truncate">{item.label}</span>
								</button>
							))}
						</div>
					)}
					{status.length > 0 && (
						// 当前状态自成一块浅底，与下面的「操作」分开扫读
						<div data-testid="title-menu-status" className="tm-block">
							{status.map((item) => (
								<MenuRow key={item.key} item={item} onChoose={choose} />
							))}
						</div>
					)}
					{groups
						.filter((g) => g.length > 0)
						.flatMap(dangerApart)
						.map((group) => (
							<div key={group[0]?.key} className="tm-block">
								{group.map((item) => (
									<MenuRow key={item.key} item={item} onChoose={choose} />
								))}
							</div>
						))}
				</>
			)}
		</div>
	);
}

/** 子页按 `divider` 分块 */
function blocks(items: readonly MenuItem[]): MenuItem[][] {
	const out: MenuItem[][] = [];
	for (const item of items) {
		const last = out.at(-1);
		if (last && !item.divider) last.push(item);
		else out.push([item]);
	}
	return out;
}

/** 会删除的那一件单独占一块 */
const dangerApart = (group: MenuItem[]): MenuItem[][] =>
	[group.filter((x) => !x.danger), group.filter((x) => x.danger)].filter(
		(g) => g.length > 0,
	);

function MenuRow({
	item,
	onChoose,
}: {
	item: Row;
	onChoose: (item: Row) => void;
}): ReactNode {
	return (
		<button
			type="button"
			{...item.attrs}
			{...(item.checked === undefined
				? { role: "menuitem" }
				: { role: "menuitemradio", "aria-checked": item.checked })}
			data-menu-key={item.key}
			disabled={item.disabled}
			onClick={() => onChoose(item)}
			className={`relative flex min-h-10 w-full items-center gap-3 px-3 py-1.5 text-left text-sm transition-colors duration-150 hover:bg-hover active:bg-active disabled:opacity-40 ${item.danger ? "font-medium text-err" : "text-fg"}`}
		>
			<span
				aria-hidden
				className={`inline-flex w-4 shrink-0 justify-center ${item.danger ? "text-err" : "text-muted"}`}
			>
				{item.leading ?? (item.icon && <Icon name={item.icon} size={16} />)}
			</span>
			<span className="min-w-0 flex-1">
				<span className="block truncate">{item.label}</span>
				{item.sub && (
					<span className="block truncate text-[11px] text-faint leading-4">
						{item.sub}
					</span>
				)}
			</span>
			{/* 勾跟在文字后、行尾提示前：占的是文字区的余量，提示与箭头不被挤开 */}
			{item.checked && (
				<Icon
					name="check"
					size={14}
					weight="bold"
					className="shrink-0 text-accent-ink"
				/>
			)}
			{item.hint && (
				<span className="shrink-0 text-faint text-xs tabular-nums">
					{item.hint}
				</span>
			)}
			{item.children && (
				<Icon name="chevronRight" size={13} className="shrink-0 text-ghost" />
			)}
		</button>
	);
}
