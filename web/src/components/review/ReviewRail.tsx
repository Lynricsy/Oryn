/**
 * 输入框上方的流程行：谁做、谁查、走到哪。收起时是一排站，当前这一站展开成主角；点开是整张流程，每个头像从原来的位置移过去。
 * 只写「轮到谁、第几次」；此刻在做什么归对话里的卡片和运行状态行。
 */
import {
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { actOnReview, useReview } from "../../api/review-queries";
import { formatCost, formatDuration } from "../../lib/format";
import {
	nowText,
	type Review,
	reviewActive,
	type Stop,
	stopsOf,
	totalsOf,
} from "../../lib/review";
import { useBreakpoint } from "../../lib/viewport";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { useTicker } from "../thread/reports/parts";
import { Icon } from "../ui/icons";
import { Button, describeError } from "../ui/primitives";
import { type Mood, MoodFace, useDoer, useFaceOf } from "./who";

const clock = (ms: number) => {
	const s = Math.max(0, Math.floor(ms / 1000));
	return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};

const moodOf = (n: Stop): Mood | undefined =>
	n.bad
		? "alert"
		: n.tone === "ok"
			? "ok"
			: n.tone === "warn"
				? "back"
				: n.tone === "err"
					? "err"
					: undefined;

const seg = (n: Stop) =>
	n.back
		? "seg-back"
		: n.tone === "live"
			? "seg-live"
			: n.tone === "ghost"
				? "seg-ghost"
				: "seg-done";

const ink = (n: Stop) =>
	n.tone === "ghost"
		? "text-faint"
		: n.tone === "warn"
			? "text-warn-ink"
			: n.tone === "err"
				? "text-err"
				: n.tone === "you"
					? "text-accent"
					: "text-fg";

/** 一站的头像或图标；`data-fk` 让开合时认出同一站。 */
function Dot({ stop: n, size }: { stop: Stop; size: number }): ReactNode {
	const faceOf = useFaceOf();
	const box = size + 6;
	if (n.who)
		return (
			<span
				data-fk={n.key}
				className={`inline-flex ${n.tone === "ghost" ? "opacity-40 grayscale" : ""}`}
			>
				<MoodFace
					face={faceOf(n.who)}
					size={size}
					mood={moodOf(n)}
					ring={n.tone === "live" ? "running" : undefined}
				/>
			</span>
		);
	return (
		<span
			data-fk={n.key}
			className="grid shrink-0 place-items-center"
			style={{ width: box, height: box }}
		>
			<span
				className={`grid place-items-center rounded-full ${
					n.tone === "you"
						? "bg-accent text-accent-fg"
						: n.tone === "ghost"
							? "border border-border-strong border-dashed text-ghost"
							: "bg-panel text-muted shadow-[0_0_0_1px_var(--line-strong)]"
				}`}
				style={{ width: size, height: size }}
			>
				{n.icon && (
					<Icon
						name={n.icon}
						size={Math.round(size * 0.46)}
						weight={n.tone === "you" ? "fill" : "regular"}
					/>
				)}
			</span>
		</span>
	);
}

/** 打开右栏的检查过程，停在某一遍。 */
export function showCheck(threadId: string, checkId: string): void {
	uiStore.getState().setReviewCheck(threadId, checkId);
	uiStore.getState().openPanel("check");
}

/** 展开：整张流程。 */
function Flow({
	threadId,
	review,
	stops,
	total,
	now,
	onClose,
}: {
	threadId: string;
	review: Review;
	stops: Stop[];
	total: { ms: number; cost: number };
	now: number;
	onClose: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const faceOf = useFaceOf();
	const list = useRef<HTMLOListElement>(null);
	const [busy, setBusy] = useState(false);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 多一站时滚到最新一站
	useLayoutEffect(() => {
		const e = list.current;
		if (!e) return;
		e.scrollTop = e.scrollHeight;
		e.scrollLeft = e.scrollWidth;
		e.toggleAttribute("data-over", e.scrollWidth > e.clientWidth + 2);
	}, [stops.length, phone]);
	const canSkip =
		review.state === "checking" || (reviewActive(review) && review.enabled);
	const skip = async () => {
		setBusy(true);
		try {
			await actOnReview(threadId, { action: "skip" });
		} catch (e) {
			showToast({ tone: "err", text: describeError(e, i18n.t) });
		}
		setBusy(false);
	};
	const sub = (n: Stop) =>
		n.note ??
		(n.at === undefined
			? undefined
			: n.end === undefined
				? clock(now - n.at)
				: formatDuration(n.end - n.at));
	const cost = (n: Stop) =>
		n.cost && n.end !== undefined ? formatCost(n.cost) : undefined;
	const openable = (n: Stop) => n.check && n.tone !== "ghost";
	const foot = (
		<div
			className={`flex items-center gap-3 text-muted text-xs tabular-nums ${phone ? "mt-1 border-[var(--glass-line)] border-t py-1.5 pr-2 pl-4" : "pr-2.5 pb-2 pl-5"}`}
		>
			<span>
				{t("crosscheck.total")}{" "}
				<b className="font-semibold text-fg">{formatCost(total.cost)}</b>
			</span>
			<span>{formatDuration(total.ms)}</span>
			<span className="flex-1" />
			{canSkip && (
				<Button
					variant="ghost"
					size="sm"
					className={phone ? "h-9!" : ""}
					pending={busy}
					onClick={() => void skip()}
				>
					{t("crosscheck.skip")}
				</Button>
			)}
			<Button
				variant="ghost"
				size="sm"
				className={phone ? "h-9!" : ""}
				aria-expanded
				onClick={onClose}
			>
				{t("crosscheck.fold")}
				<Icon name="chevronDown" size={11} className="text-faint" />
			</Button>
		</div>
	);
	const whoName = (n: Stop) =>
		n.who && (
			<span className={n.tone === "ghost" ? "text-faint" : "text-muted"}>
				{faceOf(n.who).name}
			</span>
		);
	if (phone)
		return (
			<div className="pt-2">
				<ol
					ref={list}
					className="max-h-56 overflow-y-auto overscroll-contain px-4"
				>
					{stops.map((n, k) => (
						<li
							key={n.key}
							className="relative flex h-12 items-center gap-2.5 text-sm"
						>
							{k < stops.length - 1 && (
								<span
									aria-hidden
									className={`absolute top-[41px] left-[18px] h-3.5 w-0.5 rounded-full ${stops[k + 1]?.back ? "bg-warn" : "bg-border-strong"}`}
								/>
							)}
							<Dot stop={n} size={32} />
							<button
								type="button"
								disabled={!openable(n)}
								onClick={() => n.check && showCheck(threadId, n.check.id)}
								className="flex h-full min-w-0 flex-1 items-center gap-2 text-left"
							>
								{whoName(n)}
								<span className={`truncate font-medium ${ink(n)}`}>
									{n.label}
								</span>
								{openable(n) && (
									<Icon name="chevronRight" size={11} className="text-ghost" />
								)}
							</button>
							<span className="text-muted text-xs tabular-nums">{sub(n)}</span>
							<span className="w-10 text-right text-faint text-xs tabular-nums">
								{cost(n)}
							</span>
						</li>
					))}
				</ol>
				{foot}
			</div>
		);
	return (
		<div className="flow-bed">
			<ol
				ref={list}
				className="flex justify-center overflow-x-auto px-4 pt-3.5 pb-2.5 [scrollbar-width:none] data-over:justify-start data-over:[mask-image:linear-gradient(90deg,transparent,#000_28px)]"
			>
				{stops.map((n, k) => {
					const body = (
						<>
							<Dot stop={n} size={40} />
							<span className="mt-1.5 flex gap-1.5 whitespace-nowrap text-xs">
								{whoName(n)}
								<span className={`font-medium ${ink(n)}`}>{n.label}</span>
							</span>
							<span className="whitespace-nowrap text-2xs text-faint tabular-nums">
								{sub(n) ?? "\u00a0"}
								{cost(n) && <> · {cost(n)}</>}
							</span>
						</>
					);
					return (
						<li
							key={n.key}
							className="relative min-w-[98px] max-w-[136px] flex-1"
						>
							{k > 0 && (
								<span
									aria-hidden
									className={`seg ${seg(n)} absolute top-[22px] right-[calc(50%+28px)] left-[calc(-50%+28px)]`}
								/>
							)}
							{openable(n) ? (
								<button
									type="button"
									title={t("crosscheck.viewCheck")}
									onClick={() => n.check && showCheck(threadId, n.check.id)}
									className="relative flex w-full flex-col items-center rounded-md hover:[&>span:nth-child(2)]:underline"
								>
									{body}
								</button>
							) : (
								<div className="relative flex w-full flex-col items-center">
									{body}
								</div>
							)}
						</li>
					);
				})}
			</ol>
			{foot}
		</div>
	);
}

/** 收起：走过的缩小，再往前的缩成点，没到的留一个淡影。 */
function Track({
	review,
	stops,
	phone,
	now,
}: {
	review: Review;
	stops: Stop[];
	phone: boolean;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const faceOf = useFaceOf();
	const quiet = !reviewActive(review) && review.state !== "asking";
	const current =
		review.state === "passed"
			? -1
			: stops.findIndex(
					(n) =>
						n.tone === "live" || n.tone === "you" || (quiet && n.key === "end"),
				);
	const at = current < 0 ? stops.length : current;
	const keep = phone ? 1 : 3;
	const hidden = Math.max(0, at - keep);
	const dots = hidden < 2 && !phone ? 0 : hidden;
	return (
		<span
			className={`flex min-w-0 flex-1 items-center ${quiet ? "opacity-85" : ""}`}
		>
			{stops.map((n, k) => {
				const wide = phone ? "w-3" : "w-5";
				const link = k > 0 && (
					<span
						aria-hidden
						className={`seg ${seg(n)} mx-0.5 shrink-0 ${k < dots ? "w-1.5" : k >= at ? wide : phone ? "w-2" : "w-3"}`}
					/>
				);
				if (k < dots)
					return (
						<span key={n.key} className="flex items-center">
							{link}
							<span
								data-fk={n.key}
								title={`${n.who ? `${faceOf(n.who).name} ` : ""}${n.label}`}
								className={`h-[7px] w-[7px] shrink-0 rounded-full ${n.tone === "warn" ? "bg-warn" : n.tone === "err" ? "bg-err" : "bg-[color-mix(in_oklab,var(--text)_34%,transparent)]"}`}
							/>
						</span>
					);
				if (k !== current)
					return (
						<span
							key={n.key}
							className={`flex shrink-0 items-center ${k < at && !quiet ? "opacity-75" : ""}`}
						>
							{link}
							<Dot stop={n} size={n.who ? 20 : 16} />
						</span>
					);
				return (
					<span key={n.key} className="flex min-w-0 items-center">
						{link}
						<span
							data-now=""
							className={`ml-0.5 flex h-[34px] min-w-0 items-center gap-2 rounded-full pr-3 pl-0.5 ${n.tone === "you" ? "bg-accent-soft" : n.tone === "live" ? "bg-panel shadow-[0_0_0_1px_var(--line),0_1px_3px_oklch(0_0_0/.06)]" : ""}`}
						>
							<Dot stop={n} size={n.who ? 24 : n.tone === "you" ? 20 : 18} />
							{n.who && (
								<b className="max-w-40 truncate font-semibold text-[13px]">
									{faceOf(n.who).name}
								</b>
							)}
							<span
								className={`truncate text-[13px] ${n.tone === "you" ? "font-medium text-accent-ink" : "text-muted"}`}
							>
								{nowText(t, review)}
							</span>
							{review.state === "checking" && n.at !== undefined && (
								<span className="min-w-7 shrink-0 text-right text-2xs text-faint tabular-nums">
									{clock(now - n.at)}
								</span>
							)}
						</span>
					</span>
				);
			})}
		</span>
	);
}

const EASE = "cubic-bezier(.2,.8,.2,1)";
const still = () =>
	matchMedia("(prefers-reduced-motion: reduce)").matches ||
	document.documentElement.dataset.motion === "reduce";

/** 开合：高度连续变，每一站从原来的位置移到新位置。 */
function useFlip(open: boolean) {
	const box = useRef<HTMLDivElement>(null);
	const from = useRef<{ h: number; at: Map<string, DOMRect> } | null>(null);
	const remember = () => {
		const e = box.current;
		if (!e) return;
		from.current = {
			h: e.offsetHeight,
			at: new Map(
				[...e.querySelectorAll<HTMLElement>("[data-fk]")].map((d) => [
					d.dataset.fk ?? "",
					d.getBoundingClientRect(),
				]),
			),
		};
	};
	useLayoutEffect(() => {
		const e = box.current;
		const old = from.current;
		from.current = null;
		if (!e || !old || still()) return;
		const h = e.offsetHeight;
		e.animate(
			[
				{ height: `${old.h}px`, overflow: "clip" },
				{ height: `${h}px`, overflow: "clip" },
			],
			{ duration: 260, easing: EASE },
		);
		for (const d of e.querySelectorAll<HTMLElement>("[data-fk]")) {
			const a = old.at.get(d.dataset.fk ?? "");
			const b = d.getBoundingClientRect();
			if (!a || !b.width) {
				d.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 200 });
				continue;
			}
			const x = a.left + a.width / 2 - b.left - b.width / 2;
			const y = a.top + a.height / 2 - b.top - b.height / 2 - (h - old.h);
			d.animate(
				[
					{
						transform: `translate(${x}px, ${y}px) scale(${a.width / b.width})`,
					},
					{ transform: "none" },
				],
				{ duration: 300, easing: EASE },
			);
		}
		if (!open) return;
		for (const d of e.querySelectorAll<HTMLElement>(
			"li>div>span:not([data-fk]), li>button>span:not([data-fk]), .seg",
		))
			d.animate([{ opacity: 0 }, { opacity: 1 }], {
				duration: 220,
				delay: 80,
				fill: "backwards",
			});
	}, [open]);
	return { box, remember };
}

export function ReviewRail({
	threadId,
	stay,
}: {
	threadId: string;
	/** 手机往上翻、别的各节都收起时也留着 */
	stay: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const doer = useDoer(threadId);
	const { detail } = useReview(threadId);
	const [open, setOpen] = useState(false);
	const { box, remember } = useFlip(open);
	const review = detail.review;
	const cramped = phone && review?.state === "asking";
	// 手机上要主人定时，提问卡先占地方
	useEffect(() => {
		if (cramped) setOpen(false);
	}, [cramped]);
	const stops = useMemo(() => stopsOf(t, detail, doer), [t, detail, doer]);
	const active = reviewActive(review);
	const now = useTicker(active);
	if (
		!review ||
		review.state === "idle" ||
		!(
			detail.steps.some((s) => s.check) ||
			(review.enabled && active) ||
			review.state === "asking"
		)
	)
		return null;
	const flip = (next: boolean) => {
		remember();
		setOpen(next);
	};
	const total = totalsOf(detail.steps, now);
	const settled = !active && review.state !== "asking";
	return (
		<div
			ref={box}
			data-testid="review-rail"
			data-review={review.state}
			data-dock-stay={stay && active && !open ? "" : undefined}
		>
			{open ? (
				<Flow
					threadId={threadId}
					review={review}
					stops={stops}
					total={total}
					now={now}
					onClose={() => flip(false)}
				/>
			) : (
				<button
					type="button"
					aria-expanded={false}
					aria-label={t("crosscheck.progress", { text: nowText(t, review) })}
					onClick={() => flip(true)}
					className={`relative flex w-full items-center rounded-t-[inherit] text-left transition-colors hover:bg-hover ${phone ? "h-12 gap-2 pr-3.5 pl-2.5" : "h-11 gap-3 pr-4 pl-3"}`}
				>
					<Track review={review} stops={stops} phone={phone} now={now} />
					{settled ? (
						<span className="shrink-0 text-2xs text-faint tabular-nums">
							{formatDuration(total.ms)} · {formatCost(total.cost)}
						</span>
					) : (
						review.backs > 0 &&
						!phone && (
							<span className="shrink-0 text-muted text-xs">
								{t("crosscheck.sentBack", { count: review.backs })}
							</span>
						)
					)}
					<Icon name="chevronUp" size={11} className="shrink-0 text-ghost" />
				</button>
			)}
		</div>
	);
}

/** 挤的时候的进度行：只留轮到谁、第几次。 */
export function ReviewChip({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const faceOf = useFaceOf();
	const doer = useDoer(threadId);
	const { detail } = useReview(threadId);
	const live = stopsOf(t, detail, doer).find((n) => n.tone === "live");
	if (!detail.review || !live?.who) return null;
	return (
		<span
			data-testid="review-chip"
			className="-ml-1 inline-flex shrink-0 items-center gap-1 font-medium text-fg"
		>
			<MoodFace face={faceOf(live.who)} size={18} ring="running" />
			{nowText(t, detail.review)}
		</span>
	);
}
