/**
 * 额度用完、登录失效这类失败下面的那张卡：接下来怎样、因为什么、能做什么。
 *
 * - 一副骨架装下全部情况：高度固定；按钮两格固定，左边是「换角色」，别的在右，只有一个时占满两格。换了一步只换字，
 *   下面的内容不动；
 * - 头像外的圈是等了多久。倒计时和圈各自订阅时钟，每秒只重画自己；
 * - 按钮换了以后 {@link SETTLE_MS} 之内不接点击：「停止等待」连点两下，第二下不会点到换上来的「手动重试」。
 */
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useSharedClock } from "../../lib/clock";
import type { Recovery } from "../../lib/recovery";
import { useIndex } from "../../state/stores";
import { useThreadFace } from "../rail/thread-face";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Button } from "../ui/primitives";
import { SETTLE_MS } from "../ui/twice";
import { RecoveryTag } from "./RecoveryTag";
import { RolePicker } from "./RolePicker";
import { useRecoveryActions } from "./use-actions";
import { type Action, leftText, type RecoveryView, recoveryView } from "./view";

const FACE = 38;
const SIZE = 48;
const R = SIZE / 2 - 1.5;
const LEN = 2 * Math.PI * R;
/** 刚开始等也露一点头，看得出是个进度 */
const LEAST = 0.03;

function Ring({ view }: { view: RecoveryView }): ReactNode {
	const { group, span } = view;
	const now = useSharedClock(1000, group === "wait" && span !== undefined);
	const gone = span
		? Math.min(
				1,
				Math.max(LEAST, (now - span.from) / Math.max(1, span.to - span.from)),
			)
		: undefined;
	const on = group !== "stop";
	const shape = {
		cx: SIZE / 2,
		cy: SIZE / 2,
		r: R,
		fill: "none",
		strokeWidth: 2.5,
		strokeLinecap: "round" as const,
	};
	return (
		<svg
			aria-hidden
			className={`rc-ring ${group === "wake" ? "rc-spin" : ""}`}
			viewBox={`0 0 ${SIZE} ${SIZE}`}
			width={SIZE}
			height={SIZE}
		>
			<circle
				{...shape}
				stroke="color-mix(in oklab, var(--text) 11%, transparent)"
				opacity={on ? 1 : 0}
			/>
			<g transform={`rotate(-90 ${SIZE / 2} ${SIZE / 2})`}>
				<circle
					{...shape}
					stroke="var(--info)"
					strokeDasharray={group === "queue" ? "1 6.2" : `${LEN} ${LEN}`}
					strokeDashoffset={
						group === "queue"
							? 0
							: group === "wake"
								? LEN * 0.72
								: LEN * (1 - (gone ?? 0))
					}
					opacity={
						group === "queue" || group === "wake" || gone !== undefined ? 1 : 0
					}
				/>
			</g>
		</svg>
	);
}

/** 还要等多久。到点了而控制面还没来消息时说「正在查」。 */
function Left({ until }: { until: number }): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(1000);
	return leftText(until, now, t) ?? t("recovery.sub.checking");
}

/** 换了情况、按钮刚换成别的，这么久不接点击；样子不变，不闪。 */
function useSettled(key: string): () => boolean {
	const since = useRef(Number.NEGATIVE_INFINITY);
	const shown = useRef(key);
	useLayoutEffect(() => {
		if (shown.current === key) return;
		shown.current = key;
		since.current = performance.now();
	}, [key]);
	return () => performance.now() - since.current >= SETTLE_MS;
}

/** 去别处办、办完才能接着做的那一个是主按钮；其余都一样 */
const PRIMARY: Partial<Record<Action, true>> = {
	login: true,
	continue: true,
	settings: true,
	view_previous: true,
	view_budget: true,
	view_environment: true,
};

export function RecoveryCard({
	threadId,
	recovery,
	onPrevious,
}: {
	threadId: string;
	recovery: Recovery;
	/** 滚到上一步并标出来；前面没有步骤时省略 */
	onPrevious?: (() => void) | undefined;
}): ReactNode {
	const { t, i18n } = useTranslation();
	// 只有跨零点时标题会变，一分钟看一次就够
	const now = useSharedClock(60_000);
	const view = recoveryView(recovery, now, i18n.language, t);
	const face = useThreadFace(useIndex((s) => s.threads[threadId]));
	const { act, pick, busy } = useRecoveryActions(
		threadId,
		recovery,
		onPrevious,
	);
	const situation = `${recovery.id}:${recovery.phase}:${recovery.reason}:${view.left}:${view.right}`;
	const ready = useSettled(situation);
	const button = (
		action: Action,
		held: boolean | undefined,
		more?: Partial<React.ComponentProps<typeof Button>>,
	) => (
		<Button
			variant={PRIMARY[action] ? "primary" : "secondary"}
			disabled={held}
			busy={busy === action}
			onClick={() => {
				if (ready() && busy === null) act(action);
			}}
			{...more}
		>
			<span key={action} className="rc-in">
				{t(`recovery.action.${action}`)}
			</span>
		</Button>
	);
	return (
		<section
			data-recovery={recovery.reason}
			className="rc relative rounded-lg border border-border bg-panel shadow-xs"
			aria-label={`${view.tag}，${view.title}`}
		>
			<div className="rc-box">
				<span className="rc-face">
					<Ring view={view} />
					<span className="rc-pic" title={face.name}>
						<IdentityAvatar
							identity={face.identity}
							of={face.of}
							glyph={face.glyph}
							size={FACE}
							shape="circle"
						/>
					</span>
					{view.group === "stop" && !view.own && (
						<span aria-hidden className="rc-ask">
							?
						</span>
					)}
				</span>
				<div className="min-w-0">
					<div
						key={view.title}
						className="rc-title rc-in truncate font-semibold text-[16px]/[24px] text-fg"
						title={view.title}
					>
						{view.title}
					</div>
					<div className="mt-[3px] flex min-w-0 items-center gap-2 text-muted text-xs">
						<RecoveryTag view={view} />
						{(view.until !== undefined || view.sub) && (
							<span
								key={view.until ?? view.sub}
								className="rc-in min-w-0 truncate tabular-nums"
							>
								{view.until !== undefined ? (
									<Left until={view.until} />
								) : (
									view.sub
								)}
							</span>
						)}
					</div>
				</div>
				<div className="rc-acts">
					{view.left === "change_role" ? (
						<RolePicker
							threadId={threadId}
							recovery={recovery}
							situation={situation}
							pick={pick}
							ready={() => ready() && busy === null}
							trigger={(p) => button("change_role", view.leftHeld, p)}
						/>
					) : (
						view.left && button(view.left, view.leftHeld)
					)}
					{view.right && button(view.right, view.rightHeld)}
				</div>
			</div>
			<p className="sr-only" aria-live="polite">
				{view.title}
			</p>
		</section>
	);
}
