/**
 * 要点两次才生效的按钮，收件箱的卡（`AskVerdict`）与对话里的审批卡（`ApprovalFooter`）共用。
 *
 * - 第一下只变成「再点一次，……」，底色在 {@link ARM_MS} 里退完就复原；{@link GAP_MS} 以内的第二下不算；
 * - 两种字叠在一格里，宽高从一开始就按大的那个留好：按钮和旁边的东西都不挪；
 * - 不接回车：第一下以后焦点就在它上面，按着不放会自己点到第二下。空格照常。
 */
import {
	type ReactNode,
	useEffect,
	useId,
	useLayoutEffect,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Button } from "./primitives";
import "./twice.css";

export const ARM_MS = 4000;
const GAP_MS = 500;
/** 卡刚出现、换成下一件后这么久不接点击：上一张答掉后按钮正好换到手指下面 */
export const SETTLE_MS = 450;

/** `key` 换了以后静置满 {@link SETTLE_MS} 才为真；为 null 时一直不算。会公开出去的按钮用它挡住连点的第二下。 */
export function useSettled(key: object | null): boolean {
	const [done, setDone] = useState<object | null>(null);
	useEffect(() => {
		if (!key) return;
		const timer = setTimeout(() => setDone(key), SETTLE_MS);
		return () => clearTimeout(timer);
	}, [key]);
	return key !== null && done === key;
}

export type Tone = "red" | "amber";

const TONE: Record<Tone, { button: string; drain: string }> = {
	red: {
		button: "border-err/40! bg-err/6! text-err! hover:bg-err/11!",
		drain: "bg-err/14",
	},
	amber: {
		button: "border-warn/60! bg-warn/8! text-warn-ink! hover:bg-warn/15!",
		drain: "bg-warn/22",
	},
};

export interface Twice {
	/** 点过第一下的是哪个 */
	armed: string | null;
	/** 点一下：同一个、隔够时间的第二下才执行 */
	tap: (key: string, act: () => void) => void;
	disarm: () => void;
}

/** 一张卡里同时只有一个按钮等着第二下。`reset` 变了（换了一件、动作变了）第一下就不算数。 */
export function useTwice(reset: string): Twice {
	const [first, setFirst] = useState<{ key: string; at: number } | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在换了一件时清掉
	useLayoutEffect(() => setFirst(null), [reset]);
	useEffect(() => {
		if (!first) return;
		const timer = setTimeout(() => setFirst(null), ARM_MS);
		return () => clearTimeout(timer);
	}, [first]);
	return {
		armed: first?.key ?? null,
		tap: (key, act) => {
			const now = performance.now();
			// 切到后台时定时器会停：回来时早过了时间的第一下也不算
			if (first?.key !== key || now - first.at > ARM_MS) {
				navigator.vibrate?.(8);
				setFirst({ key, at: now });
				return;
			}
			if (now - first.at < GAP_MS) return;
			setFirst(null);
			navigator.vibrate?.(14);
			act();
		},
		disarm: () => setFirst(null),
	};
}

/** 接在「再点一次，」后面：英文首字母小写。 */
const lower = (text: string) => text.charAt(0).toLowerCase() + text.slice(1);

/** 点之前、点过一下两种字叠在同一格里，占的地方不变。 */
function Swap({
	armed,
	label,
	again,
	className = "",
}: {
	armed: boolean;
	label: ReactNode;
	again: string;
	className?: string;
}): ReactNode {
	const cell =
		"col-start-1 row-start-1 min-w-0 transition-opacity duration-150";
	return (
		<span className={`relative grid min-w-0 items-center ${className}`}>
			<span
				aria-hidden={armed}
				className={`${cell} ${armed ? "opacity-0" : ""}`}
			>
				{label}
			</span>
			<span
				aria-hidden={!armed}
				className={`${cell} ${armed ? "" : "opacity-0"}`}
			>
				{again}
			</span>
		</span>
	);
}

function Drain({ tone }: { tone: Tone }): ReactNode {
	return (
		<span
			aria-hidden
			className={`twice-drain absolute inset-0 ${TONE[tone].drain}`}
			style={{ animationDuration: `${ARM_MS}ms` }}
		/>
	);
}

/** 点过第一下以后读屏念一遍：按钮自己改了名字，不是每种读屏都会报。 */
function Spoken({ text }: { text: string }): ReactNode {
	return (
		<span role="status" className="sr-only">
			{text}
		</span>
	);
}

const noEnter = (e: { key: string; preventDefault: () => void }) => {
	if (e.key === "Enter") e.preventDefault();
};
const touch = () => window.matchMedia?.("(pointer: coarse)")?.matches ?? false;
/**
 * 触屏上点它不动焦点：正在写字时一动就收键盘，按钮会从手指下面挪走。
 * 鼠标点的把焦点放上来（Safari 自己不放），Esc 才能取消第一下。
 */
const focusing = {
	onMouseDown: (e: { preventDefault: () => void }) => {
		if (touch()) e.preventDefault();
	},
	focus: (el: HTMLElement) => {
		if (!touch()) el.focus({ preventScroll: true });
	},
};

export function TwiceButton({
	tone,
	quiet = false,
	armed,
	label,
	action,
	onTap,
	disabled,
	busy,
	describedBy,
	className = "",
	...data
}: {
	tone: Tone;
	/** 次要的那个：点之前没有颜色，点过以后只写「再点一次」，不为长字多占地方 */
	quiet?: boolean;
	armed: boolean;
	/** 点之前的字 */
	label: string;
	/** 动作：「再点一次，{action}」 */
	action: string;
	onTap: () => void;
	disabled?: boolean;
	busy?: boolean;
	describedBy?: string | undefined;
	className?: string;
	"data-approval"?: string;
	"data-twice"?: string;
}): ReactNode {
	const { t } = useTranslation();
	const full = t("ui.twice.again", { action: lower(action) });
	return (
		<>
			<Button
				{...data}
				variant={quiet ? "ghost" : "secondary"}
				disabled={disabled}
				busy={busy}
				aria-label={quiet && armed ? full : undefined}
				aria-describedby={describedBy}
				className={`relative overflow-hidden ${quiet ? "border border-transparent" : ""} ${!quiet || armed ? TONE[tone].button : ""} ${className}`}
				onKeyDown={noEnter}
				onMouseDown={focusing.onMouseDown}
				onClick={(e) => {
					focusing.focus(e.currentTarget);
					onTap();
				}}
			>
				{armed && <Drain tone={tone} />}
				<Swap
					armed={armed}
					label={label}
					again={quiet ? t("ui.twice.tap") : full}
					className="text-center"
				/>
			</Button>
			<Spoken text={armed ? full : ""} />
		</>
	);
}

/** 范围更大的批准（以后都不问），一行一种：写清管到哪，也点两次。 */
export function TwiceRow({
	armed,
	label,
	scope,
	onTap,
	disabled,
}: {
	armed: boolean;
	label: string;
	scope: ReactNode;
	onTap: () => void;
	disabled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const full = t("ui.twice.again", { action: lower(label) });
	const scopeId = useId();
	return (
		<li>
			<button
				type="button"
				disabled={disabled}
				aria-label={armed ? full : label}
				aria-describedby={scopeId}
				onKeyDown={noEnter}
				onMouseDown={focusing.onMouseDown}
				onClick={(e) => {
					focusing.focus(e.currentTarget);
					onTap();
				}}
				className={`relative flex min-h-11 w-full flex-col justify-center gap-0.5 overflow-hidden rounded-md border px-3.5 py-2 text-left text-sm transition-colors duration-150 disabled:opacity-50 ${armed ? TONE.amber.button : "border-border hover:bg-hover"}`}
			>
				{armed && <Drain tone="amber" />}
				<Swap
					armed={armed}
					label={label}
					again={full}
					className="font-medium"
				/>
				{scope && (
					<span
						id={scopeId}
						className="relative whitespace-pre-wrap break-words text-muted text-xs"
					>
						{scope}
					</span>
				)}
			</button>
			<Spoken text={armed ? full : ""} />
		</li>
	);
}
