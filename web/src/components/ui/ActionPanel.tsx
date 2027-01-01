/**
 * 一组操作与设置的面板：手机上是浮起来的底座（{@link ActionSheet}），电脑上放进下拉菜单（`Menu` 的 `panel`）。
 *
 * 从上到下：`lead` 等你处理的一张卡 → `hero` 当前用着的那一份（如浏览器 Profile）→ `tiles` 一排大格子 →
 * `groups` 分块列表 → `tail` 会删除或关掉东西的那一件。
 * - 格子只放三四个短词；项目再多时顶上仍是一排格子，其余进分块列表。大字号放不下时格子自己排成行。
 * - 开关写 `on`，点了面板不关；做不了又要说明原因的写 `why`：照样点得到，点了提示原因。
 * - `confirm`：第一下原地换成一句后果和「取消 / 动作」，再点动作才执行。
 */
import {
	type CSSProperties,
	type ReactNode,
	type PointerEvent as ReactPointerEvent,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { confirmDiscard } from "../../lib/dialog-draft";
import { holdsLongEdit } from "../../lib/leave-page";
import { motionAllowed } from "../../lib/motion";
import { CardScroll } from "./CardScroll";
import { Floating } from "./Floating";
import { Icon, type IconName } from "./icons";
import { Button, Dialog, Spinner } from "./primitives";
import "./action-panel.css";

export interface PanelAction {
	key: string;
	icon?: IconName | undefined;
	/** 取代图标的头像（分块列表里的一行） */
	leading?: ReactNode;
	label: ReactNode;
	onSelect?: () => void;
	/** 开关：给出时画成开关 */
	on?: boolean;
	/** 单选：给出时选中的一行右侧打勾 */
	picked?: boolean;
	/** 行尾：当前值或箭头 */
	value?: ReactNode;
	disabled?: boolean;
	/** 悬停说明 */
	title?: string | undefined;
	/** 现在点不动的原因 */
	why?: string;
	busy?: boolean;
	confirm?: { text: string; action: string } | undefined;
	/** 会删除或关掉东西：红字 */
	danger?: boolean;
	/** 点了面板不关（进下一层，或就地看结果） */
	stay?: boolean;
	/** 整行自己排版（网页来源的图标、标题与域名），取代图标与文字 */
	card?: ReactNode;
	attrs?: Record<`data-${string}`, string> | undefined;
}

/** 一块：给 `label` 时上面有一行小标题 */
export type PanelGroup =
	| PanelAction[]
	| { label: string | undefined; items: PanelAction[] };

const itemsOf = (g: PanelGroup): PanelAction[] =>
	Array.isArray(g) ? g : g.items;

interface Place {
	/** 在下拉菜单里：各项是 menuitem */
	menu: boolean;
	testId: string;
	/** 点了会离开的一项：先关面板再执行 */
	close: () => void;
	/** 贴着那一项说一句为什么点不动 */
	hint: (at: HTMLElement, key: string) => void;
}

function Item({
	action: a,
	kind,
	place,
	onArm,
	focus = false,
}: {
	action: PanelAction;
	kind: "tile" | "row" | "tail";
	place: Place;
	onArm?: () => void;
	focus?: boolean;
}): ReactNode {
	const ref = useRef<HTMLButtonElement>(null);
	useLayoutEffect(() => {
		if (focus) ref.current?.focus({ preventScroll: true });
	}, [focus]);
	const isSwitch = a.on !== undefined;
	const isRadio = a.picked !== undefined;
	const { menu } = place;
	const press = () => {
		if (a.busy) return;
		if (!menu) navigator.vibrate?.(8);
		if (a.why) {
			if (ref.current) place.hint(ref.current, a.key);
			return;
		}
		if (a.confirm) {
			onArm?.();
			return;
		}
		if (!isSwitch && !a.stay) place.close();
		a.onSelect?.();
	};
	const glyph = a.busy ? (
		<Spinner size={kind === "tile" ? 20 : 15} />
	) : (
		a.icon && <Icon name={a.icon} size={kind === "tile" ? 24 : 17} />
	);
	const toggle = isSwitch && (
		<span aria-hidden className="switch" data-on={a.on || undefined} />
	);
	return (
		<button
			ref={ref}
			type="button"
			data-testid={`${place.testId}-${a.key}`}
			{...a.attrs}
			data-act={kind}
			data-danger={a.danger || undefined}
			data-switch={isSwitch || undefined}
			data-why={a.why ? "" : undefined}
			data-bare={glyph || a.leading ? undefined : ""}
			{...(menu
				? {
						role: isSwitch
							? "menuitemcheckbox"
							: isRadio
								? "menuitemradio"
								: "menuitem",
						"aria-checked": a.on ?? a.picked,
					}
				: isSwitch
					? { role: "switch", "aria-checked": a.on }
					: { "aria-pressed": a.picked })}
			// 忙着、点不动但要说原因时都不用 disabled：焦点留得住，点得到
			disabled={a.disabled && !a.why}
			aria-disabled={a.busy || a.why ? true : undefined}
			aria-busy={a.busy || undefined}
			title={a.why ?? a.title}
			className="act-item"
			onClick={press}
		>
			{kind === "tile" ? (
				<>
					<span className="act-pic">{toggle || glyph}</span>
					{toggle && <span className="act-glyph">{glyph}</span>}
					<span className="act-name">{a.label}</span>
				</>
			) : a.card ? (
				<span className="act-name">{a.card}</span>
			) : (
				<>
					{a.leading && !a.busy
						? a.leading
						: // 没有图标的行（如「1 小时」）不画空底座
							glyph && <span className="act-tile">{glyph}</span>}
					<span className="act-name">{a.label}</span>
					{a.value && <span className="act-value">{a.value}</span>}
					{toggle}
					{a.picked && (
						<Icon
							name="check"
							size={14}
							weight="bold"
							className="shrink-0 text-accent-ink"
						/>
					)}
				</>
			)}
		</button>
	);
}

/** 会删除或关掉东西的那一件：平时一整条，点第一下原地换成确认。 */
function Tail({
	action,
	place,
}: {
	action: PanelAction;
	place: Place;
}): ReactNode {
	const { t } = useTranslation();
	const [armed, setArmed] = useState(false);
	const back = useRef(false);
	// 等着确认时它自己已经关掉（或换成别的动作）：不再问
	const ask = armed ? action.confirm : undefined;
	useEffect(() => {
		if (armed && !action.confirm) setArmed(false);
	}, [armed, action.confirm]);
	const leave = () => {
		back.current = true;
		setArmed(false);
	};
	const role = place.menu ? ("menuitem" as const) : undefined;
	if (!ask)
		return (
			<Item
				action={action}
				kind={place.menu ? "row" : "tail"}
				place={place}
				onArm={() => setArmed(true)}
				focus={back.current}
			/>
		);
	return (
		// biome-ignore lint/a11y/useSemanticElements: 菜单里的一组菜单项，不是表单的 fieldset
		<div role="group" aria-label={ask.text} className="act-sure">
			<p>{ask.text}</p>
			<Button
				size={place.menu ? "sm" : "md"}
				variant="soft"
				role={role}
				autoFocus
				className="act-btn"
				onClick={leave}
			>
				{t("common.cancel")}
			</Button>
			<Button
				size={place.menu ? "sm" : "md"}
				variant="danger"
				role={role}
				data-testid={`${place.testId}-${action.key}-confirm`}
				className="act-btn"
				onClick={() => {
					if (!place.menu) navigator.vibrate?.(8);
					leave();
					if (!action.stay) place.close();
					action.onSelect?.();
				}}
			>
				{ask.action}
			</Button>
		</div>
	);
}

/** 贴着点的那一项说它为什么点不动；过一会儿、点了别处或原因没了就收。 */
function Why({
	at,
	text,
	onDone,
}: {
	at: HTMLElement;
	text: string;
	onDone: () => void;
}): ReactNode {
	const anchor = useRef(at);
	anchor.current = at;
	const done = useRef(onDone);
	done.current = onDone;
	useEffect(() => {
		const stop = () => done.current();
		const timer = setTimeout(stop, 2400);
		document.addEventListener("pointerdown", stop, true);
		return () => {
			clearTimeout(timer);
			document.removeEventListener("pointerdown", stop, true);
		};
	}, []);
	return (
		<Floating
			role="status"
			data-testid="action-why"
			side="top"
			align="start"
			anchor={anchor}
			className="w-max max-w-[min(16rem,calc(100vw-36px))]"
			bodyClassName="px-3 py-2 text-fg text-sm"
		>
			{text}
		</Floating>
	);
}

export function ActionPanel({
	lead,
	hero,
	tiles = [],
	groups = [],
	tail,
	menu = false,
	testId,
	close,
}: {
	lead?: ReactNode;
	hero?: ReactNode;
	tiles?: PanelAction[];
	groups?: PanelGroup[];
	tail?: PanelAction | undefined;
	menu?: boolean;
	/** 各项 `data-testid` 的前缀 */
	testId: string;
	close: () => void;
}): ReactNode {
	const [asked, setAsked] = useState<{ at: HTMLElement; key: string } | null>(
		null,
	);
	const place: Place = {
		menu,
		testId,
		close,
		hint: (at, key) => setAsked({ at, key }),
	};
	const why =
		asked &&
		[...tiles, ...groups.flatMap(itemsOf), ...(tail ? [tail] : [])].find(
			(a) => a.key === asked.key,
		)?.why;
	const shown = groups.filter((g) => itemsOf(g).length > 0);
	return (
		<div
			className="act"
			data-menu={menu || undefined}
			data-long={shown.flatMap(itemsOf).length > 7 || undefined}
		>
			{lead}
			<div
				className="act-top"
				data-hero={hero && tiles.length > 0 ? "" : undefined}
			>
				{hero && <div className="act-base act-hero">{hero}</div>}
				{tiles.length > 0 && (
					<div
						className="act-tiles"
						data-n={tiles.length}
						style={{ "--n": tiles.length } as CSSProperties}
					>
						{tiles.map((a) => (
							<Item key={a.key} action={a} kind="tile" place={place} />
						))}
					</div>
				)}
			</div>
			{shown.length > 0 && (
				<div className="act-groups">
					{shown.map((g) => {
						const rows = itemsOf(g);
						const base = (
							<div key={rows[0]?.key} className="act-base">
								{rows.map((a) => (
									<Item key={a.key} action={a} kind="row" place={place} />
								))}
							</div>
						);
						const label = Array.isArray(g) ? undefined : g.label;
						return label ? (
							<section key={rows[0]?.key} aria-label={label}>
								<p aria-hidden className="act-label">
									{label}
								</p>
								{base}
							</section>
						) : (
							base
						);
					})}
				</div>
			)}
			{tail && (
				<div className="act-base act-tail">
					<Tail key={tail.key} action={tail} place={place} />
				</div>
			)}
			{asked && why && (
				<Why
					key={asked.key}
					at={asked.at}
					text={why}
					onDone={() => setAsked(null)}
				/>
			)}
		</div>
	);
}

/** 收起的过渡：弹窗已经卸下，留一张不能点的影子滑出去，焦点和状态不用等它。 */
function slideAway(host: HTMLElement) {
	if (!motionAllowed() || typeof host.animate !== "function") return;
	const ghost = host.cloneNode(true) as HTMLElement;
	const panel = ghost.querySelector<HTMLElement>("[role=dialog]");
	if (!panel) return;
	for (const el of [ghost, ...ghost.querySelectorAll<HTMLElement>("*")]) {
		el.removeAttribute("data-testid");
		el.removeAttribute("id");
		// 重新放进页面会再播一遍入场
		el.style.animation = "none";
		el.style.transition = "none";
	}
	panel.removeAttribute("role");
	ghost.inert = true;
	ghost.ariaHidden = "true";
	ghost.dataset.ghost = "";
	document.body.append(ghost);
	const from = panel.style.transform || "none";
	const y = panel.dataset.at === "middle" ? 12 : 40;
	panel.animate(
		[
			{ transform: from, opacity: 1 },
			{ transform: `translateY(${y}px)`, opacity: 0 },
		],
		{ duration: 170, easing: "ease-in", fill: "forwards" },
	);
	ghost.firstElementChild?.animate([{ opacity: 1 }, { opacity: 0 }], {
		duration: 170,
		fill: "forwards",
	});
	setTimeout(() => ghost.remove(), 180);
}

/** 手机上浮起来的面板：离屏幕边 8，四角跟着屏幕走；竖屏在底部、能往下拖着收，横屏和平板居中。 */
export function ActionSheet({
	open,
	onClose,
	title,
	sub,
	picture,
	page = "",
	depth = 0,
	onBack,
	testId,
	children,
}: {
	open: boolean;
	onClose: () => void;
	title: string;
	sub?: ReactNode;
	/** 标题左边的头像或图标：这些操作是对谁的；翻到里面的一页时让给返回 */
	picture?: ReactNode;
	/** 翻到里面的哪一页、第几层；往里翻从右边滑进来，返回从左边 */
	page?: string;
	depth?: number;
	/** 里面的一页：标题左边给返回 */
	onBack?: (() => void) | undefined;
	testId?: string;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const head = useRef<HTMLDivElement>(null);
	const from = useRef<number | null>(null);
	useLayoutEffect(() => {
		if (!open) return;
		const panel = head.current?.closest<HTMLElement>("[role=dialog]");
		const host = panel?.parentElement;
		if (!panel || !host) return;
		// 收起时节点已经摘下，位置要趁还在页面里时记
		panel.dataset.at = window.matchMedia?.("(min-width: 640px)").matches
			? "middle"
			: "bottom";
		// 手指点开的：焦点停在标题上（读屏先读出是对谁操作），第一格不平白带着焦点框
		head.current?.querySelector("h2")?.focus({ preventScroll: true });
		// 等这次提交完：真摘下了才滑走（原地重新挂载的不算）
		return () =>
			queueMicrotask(() => {
				if (!panel.isConnected) slideAway(host);
			});
	}, [open]);
	const body = useRef<HTMLDivElement>(null);
	const seen = useRef<{ page: string; depth: number; height: number } | null>(
		null,
	);
	// 翻页：内容滑进来，面板从原来的高度长到新的；焦点原来所在的那一行已经不在，落到新标题上（读屏读出是哪一页）
	useLayoutEffect(() => {
		const panel = head.current?.closest<HTMLElement>("[role=dialog]");
		if (!open || !panel) {
			seen.current = null;
			return;
		}
		const was = seen.current;
		const height = panel.offsetHeight;
		seen.current = { page, depth, height };
		if (!was || was.page === page) return;
		if (!panel.contains(document.activeElement))
			head.current?.querySelector("h2")?.focus({ preventScroll: true });
		if (!motionAllowed() || typeof panel.animate !== "function") return;
		const timing = { duration: 240, easing: "cubic-bezier(0.22, 0.9, 0.3, 1)" };
		body.current?.animate(
			[
				{
					opacity: 0.4,
					transform: `translateX(${depth < was.depth ? -20 : 20}px)`,
				},
				{ opacity: 1, transform: "none" },
			],
			timing,
		);
		panel.animate(
			[{ height: `${was.height}px` }, { height: `${height}px` }],
			timing,
		);
	});
	/** 往下拖和返回也会丢掉写了一半的内容：和关闭钮一样先问 */
	const leave = (then: () => void) => {
		const panel = head.current?.closest<HTMLElement>("[role=dialog]");
		if (!panel || !holdsLongEdit(panel)) {
			then();
			return;
		}
		panel.style.transform = "";
		void confirmDiscard(t).then((ok) => {
			if (ok) then();
		});
	};
	const panelOf = (e: ReactPointerEvent) =>
		e.currentTarget.closest<HTMLElement>("[role=dialog]");
	const drop = (e: ReactPointerEvent, cancelled = false) => {
		const panel = panelOf(e);
		if (from.current === null || !panel) return;
		const far = e.clientY - from.current > 70;
		from.current = null;
		panel.style.transition = "";
		if (far && !cancelled) leave(onClose);
		else panel.style.transform = "";
	};
	return (
		<Dialog
			onBackKey={onBack && (() => leave(onBack))}
			open={open}
			onClose={onClose}
			title={title}
			float
			header={
				<div
					ref={head}
					className="fs-head"
					onPointerDown={(e) => {
						if (
							(e.target as Element).closest("button") ||
							panelOf(e)?.dataset.at !== "bottom"
						)
							return;
						from.current = e.clientY;
						e.currentTarget.setPointerCapture?.(e.pointerId);
						const panel = panelOf(e);
						if (panel) panel.style.transition = "none";
					}}
					onPointerMove={(e) => {
						const panel = panelOf(e);
						if (from.current !== null && panel)
							panel.style.transform = `translateY(${Math.max(0, e.clientY - from.current)}px)`;
					}}
					onPointerUp={(e) => drop(e)}
					onPointerCancel={(e) => drop(e, true)}
				>
					<span aria-hidden className="fs-grab" />
					{picture && !onBack && (
						<span aria-hidden className="fs-pic">
							{picture}
						</span>
					)}
					{onBack && (
						<button
							type="button"
							aria-label={t("common.back")}
							className="fs-round"
							onClick={() => leave(onBack)}
						>
							<i>
								<Icon name="chevronLeft" size={15} />
							</i>
						</button>
					)}
					<div className="min-w-0 flex-1">
						<h2
							tabIndex={-1}
							className={`${picture ? "line-clamp-2 text-pretty break-words leading-snug" : "truncate"} font-semibold text-base text-fg outline-none`}
						>
							{title}
						</h2>
						{sub && (
							<div className="mt-0.5 flex min-w-0 items-center gap-1.5 truncate text-muted text-xs">
								{sub}
							</div>
						)}
					</div>
				</div>
			}
		>
			<CardScroll className="fs-body">
				<div key={page} ref={body} data-testid={testId}>
					{children}
				</div>
			</CardScroll>
		</Dialog>
	);
}
