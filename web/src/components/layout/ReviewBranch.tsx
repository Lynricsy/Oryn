/**
 * 左侧栏线程行下面的审查行：骨架、行高、引导线与头像同子 agent 行（`SubagentRow`），另加「两个人来回」的样子——去查时箭头朝下，
 * 退回时整条变色、箭头朝上，拐角上写第几遍。等主人定的留着；查过了收起，线程行上只留一个小标记。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Thread } from "../../api/client";
import { workThreadPath } from "../../lib/bots";
import { checkerOf, type Review, whyText } from "../../lib/review";
import { uiStore } from "../../state/ui";
import { joinable, type Mood, MoodFace, useFaceOf } from "../review/who";
import type { AgentVisualState } from "../ui/AgentStatusAvatar";
import { Icon } from "../ui/icons";
import { usePaneLink } from "./pane-parts";

const AVATAR = 16;
const GAP = 10;

/** 这一行画成什么：在查、退回在改、等主人定。其余状态没有这一行。 */
function phaseOf(r: Review | undefined): "check" | "back" | "wait" | undefined {
	switch (r?.state) {
		case "checking":
			return "check";
		case "fixing":
			return "back";
		case "asking":
			return "wait";
	}
}

export const hasReviewRow = (r: Review | undefined): boolean =>
	phaseOf(r) !== undefined;

function Line({
	review: r,
	left,
	last,
}: {
	review: Review;
	left: string;
	last: boolean;
}): ReactNode {
	const phase = phaseOf(r);
	const back = phase === "back";
	const nth = back ? r.backs : r.backs + 1;
	return (
		<>
			<span
				aria-hidden
				key={`${r.state}${r.backs}`}
				data-line={phase}
				className={`review-line pointer-events-none absolute -top-2 bottom-1/2 z-[1] rounded-bl-[6px] border-b-[1.5px] border-l-[1.5px] ${back ? "review-up border-warn" : "border-border-strong"} ${phase === "wait" ? "border-dashed" : ""} ${phase === "check" ? "review-down" : ""}`}
				style={{ left, width: "calc(1rem - 9px)" }}
			>
				{back && (
					<svg
						aria-hidden
						width="7"
						height="5"
						viewBox="0 0 7 5"
						className="absolute -top-[2px] -left-[4.25px] text-warn"
					>
						<path
							d="M.8 4.2 3.5 1l2.7 3.2"
							fill="none"
							stroke="currentColor"
							strokeWidth="1.5"
							strokeLinecap="round"
							strokeLinejoin="round"
						/>
					</svg>
				)}
				{phase === "check" && (
					<svg
						aria-hidden
						width="5"
						height="7"
						viewBox="0 0 5 7"
						className="absolute -right-[1px] -bottom-[4.25px] text-muted"
					>
						<path
							d="M.8.8 4 3.5.8 6.2"
							fill="none"
							stroke="currentColor"
							strokeWidth="1.5"
							strokeLinecap="round"
							strokeLinejoin="round"
						/>
					</svg>
				)}
			</span>
			{(back || (phase === "check" && nth > 1)) && (
				<span
					aria-hidden
					className={`absolute top-0.5 z-[2] grid h-[13px] w-[13px] -translate-x-1/2 place-items-center rounded-full font-semibold text-[9px] tabular-nums leading-none ring-2 ring-[var(--raised)] ${back ? "bg-warn text-[oklch(0.25_0.05_78)]" : "bg-[color-mix(in_oklab,var(--text)_14%,var(--raised))] text-muted"}`}
					style={{ left: `calc(${left} + .75px)` }}
				>
					{nth}
				</span>
			)}
			{!last && (
				<span
					aria-hidden
					className="pointer-events-none absolute top-4 bottom-0 z-[1] border-border-strong border-l-[1.5px]"
					style={{ left }}
				/>
			)}
		</>
	);
}

function Row({
	thread,
	review: r,
	depth,
	last,
}: {
	thread: Thread;
	review: Review;
	depth: number;
	last: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { anchor, isActive } = usePaneLink(workThreadPath(thread));
	const face = useFaceOf()(checkerOf(r));
	const phase = phaseOf(r);
	const failed =
		phase === "wait" && r.reason !== "rounds" && r.reason !== "broke";
	const broke = r.reason === "broke";
	const verb =
		phase === "check"
			? r.backs > 0
				? t("crosscheck.checkNth", { n: r.backs + 1 })
				: t("crosscheck.checking")
			: failed
				? t("crosscheck.failed")
				: "";
	const now =
		phase === "check"
			? r.activity
			: phase === "back"
				? t("crosscheck.waitFix", { count: r.items })
				: failed
					? whyText(t, r.reason)
					: broke
						? r.items > 0
							? t("crosscheck.leftUndone", { count: r.items })
							: ""
						: t("crosscheck.left", { count: r.items });
	const ring: AgentVisualState | undefined =
		phase === "check" ? "running" : phase === "back" ? "pending" : undefined;
	const mood: Mood | undefined = failed
		? "alert"
		: r.reason === "rounds"
			? "back"
			: undefined;
	const pad = `${1.5 + depth}rem`;
	return (
		<div className="relative" data-review={r.state}>
			<Line review={r} left={`calc(${0.5 + depth}rem + 6px)`} last={last} />
			<a
				href={anchor.href}
				onClick={(e) => {
					if (isActive) {
						e.preventDefault();
						uiStore.getState().openPanel("check");
						return;
					}
					uiStore.getState().enterReview(thread.id);
					anchor.onClick(e);
				}}
				title={`${joinable(face.name)}${verb}${verb ? "，" : ""}${t("crosscheck.viewCheck")}`}
				className={`sb-row relative flex min-h-8 w-full flex-col justify-center rounded-lg py-1 pr-2 text-left text-sm transition-colors duration-150 hover:bg-[var(--sb-hover)] ${phase === "check" ? "text-fg" : "text-muted hover:text-fg"}`}
				style={{ paddingLeft: `calc(${pad} + ${AVATAR + 6 + GAP}px)` }}
			>
				<span className="flex min-w-0 items-baseline gap-1.5 leading-5">
					<span className="truncate">{face.name}</span>
					{verb && (
						<span
							className={`shrink-0 text-2xs ${failed ? "text-warn-ink" : "text-faint"}`}
						>
							{verb}
						</span>
					)}
					<span className="flex-1" />
					{r.backs > 0 && phase !== "back" && (
						<span className="shrink-0 text-2xs text-faint">
							{t("crosscheck.sentBack", { count: r.backs })}
						</span>
					)}
				</span>
				{now && (
					<span className="block truncate text-2xs text-faint leading-4">
						{now}
					</span>
				)}
			</a>
			<span
				className="pointer-events-none absolute top-1/2 z-[1] flex -translate-y-1/2"
				style={{ left: pad }}
			>
				<MoodFace
					face={face}
					size={AVATAR}
					ring={ring}
					mood={mood}
					dim={phase === "back" || broke}
				/>
			</span>
		</div>
	);
}

/** 排在普通子 agent 和子线程前面；查过了收起，退场时还画着最后的样子。 */
export function ReviewBranch({
	thread,
	depth,
	more,
}: {
	thread: Thread;
	depth: number;
	/** 下面还有子 agent 或子线程 */
	more: boolean;
}): ReactNode {
	const live = hasReviewRow(thread.review) ? thread.review : undefined;
	const kept = useRef(live);
	const [shown, setShown] = useState(live !== undefined);
	if (live) kept.current = live;
	useEffect(() => {
		if (live) {
			setShown(true);
			return;
		}
		const timer = setTimeout(() => setShown(false), 260);
		return () => clearTimeout(timer);
	}, [live]);
	const review = live ?? kept.current;
	if (!review || !(live || shown)) return null;
	return (
		<div className={`review-fold ${live ? "" : "review-shut"}`}>
			<div className="min-h-0">
				<Row thread={thread} review={review} depth={depth} last={!more} />
			</div>
		</div>
	);
}

/** 查过了以后线程行上只剩这个小标记。 */
export function ReviewMark({ review: r }: { review: Review }): ReactNode {
	const { t } = useTranslation();
	const name = joinable(useFaceOf()(checkerOf(r)).name);
	const label = r.backs
		? t("crosscheck.markBacks", { name, count: r.backs })
		: t("crosscheck.mark", { name });
	return (
		<span
			role="img"
			data-review-mark=""
			aria-label={label}
			title={label}
			className="inline-flex shrink-0 text-ok"
		>
			<Icon name="checkCircle" size={12} aria-hidden />
		</span>
	);
}
