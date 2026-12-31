/**
 * 右侧栏里「点开一层」的外层与那一层本身：Bot、群聊的侧栏（`Rail`）用它，别的侧栏也直接用。
 * 点开时下面那页保持挂载、只是 `inert`，返回后滚动位置和焦点都在原处；Esc 与返回手势先退出这一层。
 */
import {
	createContext,
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useBackGuard } from "../../lib/back-guard";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { Icon } from "../ui/icons";
import { RailCollapse } from "./RailToggle";
import "./rail.css";

/** 开着的一层：它自己的返回（写到一半时它会先问），和打开它时焦点所在的地方。 */
interface Entry {
	back: { current: () => void };
	from: Element | null;
}
interface Host {
	add: (entry: Entry) => () => void;
	/** 从里面开的一层（`RailPortal`）挂在这里 */
	el: HTMLElement | null;
	/** 收起整个侧栏；不能收起的（手机整页、双屏常驻）为 undefined */
	onClose: (() => void) | undefined;
}
const HostContext = createContext<Host | null>(null);

export function RailHost({
	label,
	testId,
	compact = false,
	cover = false,
	layer,
	onLayerClose,
	onExit,
	onClose,
	children,
}: {
	label: string;
	testId: string;
	/** 手机整页 */
	compact?: boolean;
	/** 里面点开的一层盖住外面整页（`data-rail-cover`，连同页头），返回手势先退出它 */
	cover?: boolean;
	/** 点开的一层（`RailLayer`）；空时是下面那页 */
	layer?: ReactNode;
	onLayerClose?: () => void;
	/** 整页显示时给：返回手势先退出开着的那一层，再离开侧栏 */
	onExit?: (() => void) | undefined;
	/** 能收起时给：点开的一层右上角也有收起按钮。下面那页的由调用方放 */
	onClose?: (() => void) | undefined;
	children: ReactNode;
}): ReactNode {
	const [entries, setEntries] = useState<readonly Entry[]>([]);
	const [el, setEl] = useState<HTMLElement | null>(null);
	const host = useMemo<Host>(
		() => ({
			add: (entry) => {
				setEntries((list) => [...list, entry]);
				return () => setEntries((list) => list.filter((x) => x !== entry));
			},
			el,
			onClose,
		}),
		[el, onClose],
	);
	const place = useCallback(
		(node: HTMLElement | null) =>
			setEl((cover && node?.closest<HTMLElement>("[data-rail-cover]")) || node),
		[cover],
	);
	const open = Boolean(layer) || entries.length > 0;
	const closeLayer = () => (entries.at(-1)?.back.current ?? onLayerClose)?.();
	useBackGuard(onExit !== undefined || (cover && open), () =>
		open ? closeLayer() : onExit?.(),
	);
	const under = useRef<HTMLDivElement>(null);
	const was = useRef(entries);
	// 退出一层：焦点回到打开它的地方，露出来的那页从另一侧回来
	useLayoutEffect(() => {
		const before = was.current;
		was.current = entries;
		if (entries.length >= before.length) {
			if (entries.length > 0) under.current?.removeAttribute("data-back");
			return;
		}
		if (entries.length === 0) under.current?.setAttribute("data-back", "");
		const from = before.find((x) => !entries.includes(x))?.from;
		if (from instanceof HTMLElement) from.focus({ preventScroll: true });
	}, [entries]);

	return (
		<section
			ref={place}
			className="rail"
			aria-label={label}
			data-testid={testId}
			data-compact={compact ? "" : undefined}
			onKeyDown={(e) => {
				if (e.key !== "Escape" || !open || e.defaultPrevented) return;
				// 从这里打开的弹窗挂在别处，事件仍会冒到这里；它自己处理
				if (!el?.contains(e.target as Node)) return;
				if (e.nativeEvent.isComposing) return;
				e.stopPropagation();
				closeLayer();
			}}
		>
			<HostContext.Provider value={host}>
				<div
					ref={under}
					className="rail-under flex min-h-0 flex-1 flex-col"
					inert={open}
				>
					{children}
				</div>
				{cover && layer && el ? createPortal(layer, el) : layer}
			</HostContext.Provider>
		</section>
	);
}

/** 从侧栏里任何一处点开的一层：内容留在原处的组件里，画面盖住整个 `RailHost`，可以一层叠一层。 */
export function RailPortal({ children }: { children: ReactNode }): ReactNode {
	const el = useContext(HostContext)?.el;
	return el ? createPortal(children, el) : null;
}

/** 点开的一层：盖住 `RailHost`，左上角返回；能收起的侧栏，收起按钮仍在右上角。 */
export function RailLayer({
	back,
	onBack,
	heading,
	big = false,
	actions,
	bar,
	foot,
	children,
	testId,
}: {
	/** 返回到哪里；给了 `heading` 时只读给读屏 */
	back: string;
	onBack: () => void;
	/** 这一层自己的标题，放在返回箭头后面 */
	heading?: ReactNode;
	/** 铺满整页：左上角不放返回，由 `actions` 里的收回退出 */
	big?: boolean;
	actions?: ReactNode;
	/** 顶栏下面不跟着滚的一段 */
	bar?: ReactNode;
	foot?: ReactNode;
	children: ReactNode;
	testId: string;
}): ReactNode {
	const btn = useRef<HTMLButtonElement>(null);
	useEffect(() => btn.current?.focus({ preventScroll: true }), []);
	const host = useContext(HostContext);
	const add = host?.add;
	const collapse = host?.onClose;
	const latest = useRef(onBack);
	useLayoutEffect(() => {
		latest.current = onBack;
	});
	const [from] = useState(() => document.activeElement);
	useLayoutEffect(() => add?.({ back: latest, from }), [add, from]);
	return (
		<div className="rail-layer" data-testid={testId}>
			<div
				className="rail-layer-top"
				data-window-drag=""
				data-big={big ? "" : undefined}
			>
				{big ? (
					<ChromeLead />
				) : (
					<button
						ref={btn}
						type="button"
						data-testid="rail-back"
						aria-label={heading ? back : undefined}
						title={heading ? back : undefined}
						onClick={onBack}
						className={`tap flex h-8 min-w-0 items-center gap-1 rounded-sm text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-fg ${heading ? "shrink-0 px-1.5" : "pr-2.5 pl-1.5"}`}
					>
						<Icon name="chevronLeft" size={16} aria-hidden />
						{!heading && <span className="truncate">{back}</span>}
					</button>
				)}
				{heading ?? <span className="flex-1" />}
				{actions}
				{!big && collapse && <RailCollapse onClose={collapse} />}
				<ChromeTail />
			</div>
			{bar}
			<div className="rail-scroll">{children}</div>
			{foot}
		</div>
	);
}
