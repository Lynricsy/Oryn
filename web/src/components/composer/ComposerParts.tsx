/**
 * 输入框的共用外观：线程输入区（`Composer`）与子 agent 页的引导框（`SubagentComposer`）都由这几件拼成，
 * 尺寸、边距与按钮只写在这里。放什么内容（模式、模型、读数）由各自决定。
 */
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { useSendKey } from "../../lib/composer";
import { composerShortcuts, formatCombo } from "../../lib/shortcuts";
import { useCoarsePointer } from "../../lib/viewport";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";

/** 文字离托盘边 20px（32px 大圆角下不贴弧线），与首页托盘同一套内边距。 */
export const INPUT_PAD = "px-5 pt-4 pb-1.5";

/** 输入框本体；`expanded` 时填满放大编辑层，否则随内容长高到 40% 窗口高。 */
export const composerInputClass = (
	expanded: boolean,
	pad: string = INPUT_PAD,
	min = "min-h-[52px]",
): string =>
	`relative block w-full resize-none bg-transparent ${expanded ? "min-h-0 flex-1" : `max-h-[40vh] ${min}`} ${pad} text-[14px] leading-5 outline-none placeholder:text-faint focus-visible:outline-none`;

/** 发送钮的悬停提示，带上当前的发送键（「发送 · Ctrl+Enter」）；触屏没有按键可提示。 */
export function useSendTitle(label: string): string {
	const send = useSendKey();
	const coarse = useCoarsePointer();
	const combo = composerShortcuts(send).find((s) => s.action === "prompt")
		?.combos[0];
	return coarse || !combo ? label : `${label} · ${formatCombo(combo)}`;
}

/** 发送钮。空态只降不透明度，仍是强调色实心方块（D 稿）。 */
export function SendKey({
	label,
	title,
	disabled,
	waiting = false,
	text,
	onClick,
}: {
	label: string;
	title?: string;
	disabled: boolean;
	/** 发出去会连带做的事，写在键上（「不等了，发送」） */
	text?: string | undefined;
	/** 已发出、还没应答：转圈 */
	waiting?: boolean;
	onClick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			aria-label={label}
			title={title}
			disabled={disabled}
			aria-busy={waiting}
			onClick={onClick}
			data-wordy={text ? "" : undefined}
			className={`ml-1.5 inline-flex h-8 ${text ? "gap-1.5 px-2.5" : "w-8"} shrink-0 items-center justify-center rounded-lg bg-accent text-accent-fg shadow-xs transition-[scale,filter,opacity] duration-150 ease-out hover:brightness-110 active:scale-95 disabled:pointer-events-none disabled:opacity-60 disabled:shadow-none`}
		>
			{text && (
				<span className="whitespace-nowrap font-medium text-xs transition-opacity duration-150 starting:opacity-0">
					{text}
				</span>
			)}
			{waiting ? (
				<Spinner size={14} />
			) : (
				<Icon name="send" size={16} weight="bold" />
			)}
		</button>
	);
}

/**
 * 工具行：附件 + 分隔、可换行的选项（`children`）、放大、停止 + 发送。放大、停止与发送始终在第一行最右；
 * 放不下的选项在自己的容器里折到下一行。
 */
export function ComposerToolRow({
	attach,
	expand,
	keys,
	children,
}: {
	attach?: ReactNode;
	expand: ReactNode;
	keys: ReactNode;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="group/tools flex items-start gap-0.5 px-3 pb-2">
			{attach && (
				<div className="flex h-8 shrink-0 items-center">
					{attach}
					<span
						aria-hidden
						className="mx-1.5 h-[18px] w-px shrink-0 bg-[var(--glass-line)]"
					/>
				</div>
			)}
			<div
				className={`@container flex min-h-8 min-w-0 flex-1 flex-wrap items-center gap-0.5 group-has-data-wordy/tools:flex-nowrap group-has-data-wordy/tools:overflow-hidden ${attach ? "" : "pl-2"}`}
			>
				{children}
			</div>
			{/* 手机上键上写了字就先让出放大 */}
			<div className="flex h-8 shrink-0 items-center group-has-data-wordy/tools:max-sm:hidden">
				{expand}
			</div>
			{keys}
		</div>
	);
}

/** 放不下时依次让出的东西，前面的先让；样式在 index.css 的 `[data-yielded]`。额度的横条是主角，最后才变短。 */
const YIELD = ["hit", "rate", "cost", "cycle", "name", "status", "gap", "bar"];

/** 最后一样超出了右边的留白（留白也要算，scrollWidth 不管这一段） */
function overflows(el: HTMLElement): boolean {
	const last = el.lastElementChild?.getBoundingClientRect().right ?? 0;
	const edge =
		el.getBoundingClientRect().right -
		Number.parseFloat(getComputedStyle(el).paddingRight);
	return last > edge + 0.5;
}

/** 输入框下面的状态行。放不下时按实际宽度一样一样让，够了就停。 */
export function ComposerFooter({
	children,
}: {
	children: ReactNode;
}): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const fold = () => {
			let n = 0;
			do el.dataset.yielded = YIELD.slice(0, n).join(" ");
			while (overflows(el) && n++ < YIELD.length);
		};
		// 各读数自己更新、不经过这里，所以看每一样的宽度
		const ro = new ResizeObserver(fold);
		const watch = () => {
			ro.disconnect();
			ro.observe(el);
			for (const c of el.querySelectorAll("*"))
				if (c.parentElement?.closest("[data-yield]") === null) ro.observe(c);
			fold();
		};
		const mo = new MutationObserver(watch);
		mo.observe(el, { childList: true, subtree: true, characterData: true });
		watch();
		return () => {
			ro.disconnect();
			mo.disconnect();
		};
	}, []);
	return (
		<div
			ref={ref}
			data-testid="composer-footer"
			data-composer-aside=""
			className="flex min-h-8 items-center gap-3.5 border-[var(--glass-line)] border-t px-5 py-[7px] text-2xs text-faint leading-4"
		>
			{children}
		</div>
	);
}
