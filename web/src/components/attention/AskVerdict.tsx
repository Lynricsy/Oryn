/**
 * 要拿主意的那两个按钮：不做在左，做在右，写的是动作，不写「是 / 否」。
 * 实心的点一次就生效；描边浅底的要点两次（`Act.twice`）：第一下变成「再点一次，……」，{@link ARM_MS} 不点复原，
 * {@link GAP_MS} 以内的第二下不算。要点两次的不接回车；没办成再试也一样点两次。
 * 卡刚出现的 {@link SETTLE_MS} 内不接点击：上一张答掉后按钮正好换到手指下面。
 */
import {
	type MouseEvent,
	type ReactNode,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Act, Reply } from "../../lib/ask-view";
import { Icon } from "../ui/icons";
import { Button } from "../ui/primitives";

export const ARM_MS = 4000;
const GAP_MS = 500;
export const SETTLE_MS = 450;
/** 答完停多久给人看结果，再换下一件或收起 */
export const HOLD_MS = 760;

const TWICE = {
	red: {
		button: "border-err/40! bg-err/6! text-err! hover:bg-err/11!",
		drain: "bg-err/14",
	},
	amber: {
		button: "border-warn/60! bg-warn/8! text-warn-ink! hover:bg-warn/15!",
		drain: "bg-warn/22",
	},
} as const;

/** 手机上按钮高 40、两头全圆，两个撑满一行。 */
export const ASK_BUTTON = "max-sm:h-10 max-sm:rounded-full max-sm:px-4";

/** 标在按钮上的键；触屏和列表里不显示（见 `ask-card.css`）。 */
export function AskKey({
	children,
	on = false,
}: {
	children: ReactNode;
	/** 在实心按钮上 */
	on?: boolean;
}): ReactNode {
	return (
		<span
			aria-hidden
			data-ask-key=""
			className={`ml-1 grid h-[18px] min-w-[18px] place-items-center rounded-xs px-1 font-sans text-2xs leading-none pointer-coarse:hidden ${on ? "bg-current/18" : "bg-fg/7 text-muted"}`}
		>
			{on ? <span className="text-accent-fg">{children}</span> : children}
		</span>
	);
}

export function AskVerdict({
	act,
	busy,
	retry,
	send,
}: {
	act: Act;
	busy: Reply | null;
	/** 上次没办成的那一份 */
	retry: Reply | undefined;
	send: (reply: Reply, done: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [armed, setArmed] = useState(0);
	const [wide, setWide] = useState(false);
	const shown = useRef(performance.now());
	// 眼前的条数变了：第一下不算数，看清新的再点
	const { yes } = act;
	useEffect(() => {
		void yes;
		setArmed(0);
	}, [yes]);
	useEffect(() => {
		if (!armed) return;
		const timer = setTimeout(() => setArmed(0), ARM_MS);
		return () => clearTimeout(timer);
	}, [armed]);
	const { approve } = act;
	const again = retry !== undefined && same(retry, approve);
	// 没办成再来也一样：要点两次的还是两次，不接回车
	const two = act.twice ? TWICE[act.twice] : undefined;
	const press = () => {
		if (!approve) return;
		if (two && !armed) {
			navigator.vibrate?.(8);
			setArmed(performance.now());
			return;
		}
		if (two && performance.now() - armed < GAP_MS) return;
		setArmed(0);
		navigator.vibrate?.(14);
		send(approve, act.done);
	};
	const settle = (e: MouseEvent) => {
		if (performance.now() - shown.current >= SETTLE_MS) return;
		e.preventDefault();
		e.stopPropagation();
	};
	return (
		<div className="flex w-full flex-col gap-3" onClickCapture={settle}>
			{wide && act.more.length > 0 && (
				<ul className="ask-swap m-0 flex list-none flex-col gap-2 p-0">
					{act.more.map((m) => (
						<Wider
							key={m.key}
							label={m.label}
							scope={m.scope}
							disabled={busy !== null}
							onSure={() => send(m.reply, act.done)}
						/>
					))}
				</ul>
			)}
			<div className="ask-acts flex w-full items-center justify-end gap-2">
				{approve && act.more.length > 0 && (
					<button
						type="button"
						aria-expanded={wide}
						onClick={() => setWide((v) => !v)}
						className="ask-more tap mr-auto inline-flex h-8 items-center gap-1 rounded-sm text-muted text-sm transition-colors duration-150 hover:text-fg"
					>
						{t("attention.ask.wider")}
						<Icon
							name="chevronDown"
							size={11}
							aria-hidden
							className={`transition-transform duration-200 ${wide ? "rotate-180" : ""}`}
						/>
					</button>
				)}
				<Button
					data-approval="deny"
					className={ASK_BUTTON}
					disabled={busy !== null && !same(busy, act.deny)}
					busy={same(busy, act.deny)}
					onClick={() => send(act.deny, act.denied)}
				>
					{act.no}
				</Button>
				{approve && (
					<Button
						data-approval="approve"
						data-ask-main={two ? undefined : ""}
						data-twice={two ? act.twice : undefined}
						variant={two ? "secondary" : "accent"}
						disabled={busy !== null && !same(busy, approve)}
						busy={same(busy, approve)}
						className={`relative overflow-hidden ${ASK_BUTTON} ${two?.button ?? ""}`}
						// 第一下以后焦点就在它上面，回车会触发浏览器自带的点击：要点两次的只认点按和空格
						onKeyDown={
							two
								? (e) => {
										if (e.key === "Enter") e.preventDefault();
									}
								: undefined
						}
						onClick={press}
					>
						{armed > 0 && two && (
							<span
								aria-hidden
								className={`ask-drain absolute inset-0 ${two.drain}`}
								style={{ animationDuration: `${ARM_MS}ms` }}
							/>
						)}
						{/* 两种字叠在一格里，按钮不跟着变宽 */}
						<span className="relative grid">
							<span
								aria-hidden={armed > 0}
								className={`col-start-1 row-start-1 inline-flex items-center justify-center transition-opacity duration-150 ${armed ? "opacity-0" : ""}`}
							>
								{again ? t("attention.ask.retry") : act.yes}
								{!two && <AskKey on>↵</AskKey>}
							</span>
							{two && (
								<span
									aria-hidden={armed === 0}
									className={`col-start-1 row-start-1 text-center transition-opacity duration-150 ${armed ? "" : "opacity-0"}`}
								>
									{t("attention.ask.again", { action: lower(act.yes) })}
								</span>
							)}
						</span>
					</Button>
				)}
			</div>
		</div>
	);
}

/** 接在「再点一次，」后面：英文首字母小写。 */
const lower = (text: string) => text.charAt(0).toLowerCase() + text.slice(1);

const same = (a: Reply | null | undefined, b: Reply | undefined): boolean =>
	a != null && b !== undefined && JSON.stringify(a) === JSON.stringify(b);

/** 范围更大的批准（以后都不问）：写清管到哪，也点两次。 */
function Wider({
	label,
	scope,
	disabled,
	onSure,
}: {
	label: string;
	scope: string;
	disabled: boolean;
	onSure: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [armed, setArmed] = useState(0);
	useEffect(() => {
		if (!armed) return;
		const timer = setTimeout(() => setArmed(0), ARM_MS);
		return () => clearTimeout(timer);
	}, [armed]);
	return (
		<li>
			<button
				type="button"
				disabled={disabled}
				onKeyDown={(e) => {
					if (e.key === "Enter") e.preventDefault();
				}}
				onClick={() => {
					if (!armed) return setArmed(performance.now());
					if (performance.now() - armed >= GAP_MS) onSure();
				}}
				className={`relative flex min-h-11 w-full flex-col justify-center gap-0.5 overflow-hidden rounded-md border px-3.5 py-2 text-left text-sm transition-colors duration-150 ${armed ? TWICE.amber.button : "border-border hover:bg-hover"}`}
			>
				{armed > 0 && (
					<span
						aria-hidden
						className={`ask-drain absolute inset-0 ${TWICE.amber.drain}`}
						style={{ animationDuration: `${ARM_MS}ms` }}
					/>
				)}
				<span className="relative font-medium">
					{armed ? t("attention.ask.again", { action: lower(label) }) : label}
				</span>
				{scope && (
					<span className="relative whitespace-pre-wrap break-words text-muted text-xs">
						{scope}
					</span>
				)}
			</button>
		</li>
	);
}
