/**
 * 要拿主意的那两个按钮：不做在左，做在右，写的是动作，不写「是 / 否」。
 * 实心的点一次就生效；描边浅底的要点两次（`Act.twice`，见 `ui/twice`），没办成再试也一样点两次。
 * 卡刚出现的 {@link SETTLE_MS} 内不接点击：上一张答掉后按钮正好换到手指下面。
 */
import { type MouseEvent, type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Act, Reply } from "../../lib/ask-view";
import { Icon } from "../ui/icons";
import { Button } from "../ui/primitives";
import { SETTLE_MS, TwiceButton, TwiceRow, useTwice } from "../ui/twice";

/** 答完停多久给人看结果，再换下一件或收起 */
export const HOLD_MS = 760;

/** 批准那个按钮在 `useTwice` 里的名字 */
const APPROVE = "approve";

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
	const [wide, setWide] = useState(false);
	const shown = useRef(performance.now());
	// 眼前的条数变了：第一下不算数，看清新的再点
	const { armed, tap } = useTwice(act.yes);
	const { approve } = act;
	const again = retry !== undefined && same(retry, approve);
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
						<TwiceRow
							key={m.key}
							armed={armed === m.key}
							label={m.label}
							scope={m.scope}
							disabled={busy !== null}
							onTap={() => tap(m.key, () => send(m.reply, act.done))}
						/>
					))}
				</ul>
			)}
			<div className="ask-acts relative flex w-full items-center justify-end gap-2">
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
				{approve &&
					(act.twice ? (
						<TwiceButton
							data-approval="approve"
							data-twice={act.twice}
							tone={act.twice}
							armed={armed === APPROVE}
							label={again ? t("attention.ask.retry") : act.yes}
							action={act.yes}
							disabled={busy !== null && !same(busy, approve)}
							busy={same(busy, approve)}
							className={ASK_BUTTON}
							onTap={() => tap(APPROVE, () => send(approve, act.done))}
						/>
					) : (
						<Button
							data-approval="approve"
							data-ask-main=""
							variant="accent"
							disabled={busy !== null && !same(busy, approve)}
							busy={same(busy, approve)}
							className={ASK_BUTTON}
							onClick={() => {
								navigator.vibrate?.(14);
								send(approve, act.done);
							}}
						>
							{again ? t("attention.ask.retry") : act.yes}
							<AskKey on>↵</AskKey>
						</Button>
					))}
			</div>
		</div>
	);
}

const same = (a: Reply | null | undefined, b: Reply | undefined): boolean =>
	a != null && b !== undefined && JSON.stringify(a) === JSON.stringify(b);
