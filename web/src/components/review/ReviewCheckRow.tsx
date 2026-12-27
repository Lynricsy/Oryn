/** 转录里的一遍检查：进行中一张薄卡，过了一行，退回一张列着要改什么的卡；后来又查过的收成一行。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useReview, useThreadChecks } from "../../api/review-queries";
import { formatCost, formatDuration } from "../../lib/format";
import {
	checkerOf,
	checkLive,
	fateOf,
	type ReviewStep,
	totalsOf,
	whyText,
} from "../../lib/review";
import { useBreakpoint } from "../../lib/viewport";
import { useTranscriptContext } from "../transcript/context";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { ReviewItems } from "./ReviewItems";
import { showCheck } from "./ReviewRail";
import { MoodFace, useFaceOf } from "./who";

const LINE =
	"mt-2 flex min-h-8 w-full items-center gap-2 rounded-md px-1 text-left text-[12.5px] text-muted transition-colors hover:text-fg";

/** 一件事的步骤：现在这件用控制面给的（带改的那几段），更早的只有检查。 */
export function useStepsOf(threadId: string, checkId: string) {
	const { review, detail } = useReview(threadId);
	const current = detail.steps.some((s) => s.check?.id === checkId);
	const all = useThreadChecks(threadId, !current);
	const cycle = all?.find((c) => c.id === checkId)?.cycle;
	const steps: readonly ReviewStep[] = current
		? detail.steps
		: (all ?? [])
				.filter((c) => c.cycle === cycle)
				.reverse()
				.map((check) => ({
					kind: "check",
					at: check.createdAt,
					end: check.finishedAt,
					costUsd: check.costUsd,
					check,
				}));
	return {
		steps,
		index: steps.findIndex((s) => s.check?.id === checkId),
		review: current ? detail.review : undefined,
		activity: current ? review?.activity : undefined,
	};
}

export function ReviewCheckRow({ checkId }: { checkId: string }): ReactNode {
	const { threadId } = useTranscriptContext();
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const faceOf = useFaceOf();
	const [open, setOpen] = useState<boolean | null>(null);
	const { steps, index, review, activity } = useStepsOf(threadId, checkId);
	const step = steps[index];
	const check = step?.check;
	if (!check) return null;
	const face = faceOf(checkerOf(check));
	const name = face.name;
	const go = () => showCheck(threadId, checkId);
	const chevron = (
		<Icon name="chevronRight" size={11} className="shrink-0 text-ghost" />
	);
	if (checkLive(check))
		return (
			<button
				type="button"
				data-check="now"
				onClick={go}
				className="mt-3 flex min-h-12 w-full items-center gap-2.5 rounded-lg border border-border bg-panel/60 px-3 text-left transition-colors hover:bg-hover"
			>
				<MoodFace face={face} size={28} ring="running" />
				<span className="max-w-[40%] shrink-0 truncate font-semibold text-[14px]">
					{face.name}
				</span>
				<span className="min-w-0 flex-1 truncate text-muted text-sm">
					{activity ??
						t(
							check.state === "preparing"
								? "crosscheck.preparing"
								: "crosscheck.checking",
						)}
				</span>
				{chevron}
			</button>
		);
	const took = formatDuration((step.end ?? step.at) - step.at);
	if (check.state === "passed") {
		// 换人查多花的：每一遍查，加上退回去改的。更早的事没有改的明细，只写这一遍用时
		const since = steps.slice(steps.findIndex((s) => s.check));
		const extra = review && totalsOf(since, Date.now());
		const split = (checks: boolean) =>
			formatCost(
				totalsOf(
					since.filter((s) => !!s.check === checks),
					0,
				).cost,
			);
		return (
			<button type="button" data-check="passed" onClick={go} className={LINE}>
				<MoodFace face={face} size={24} mood="ok" />
				<span className="min-w-0 flex-1 truncate font-medium text-[13.5px] text-fg">
					{t("crosscheck.passed", { name })}
				</span>
				<span
					className="shrink-0 tabular-nums"
					title={
						extra && since.some((s) => !s.check)
							? t("crosscheck.costSplit", {
									checks: split(true),
									fixes: split(false),
								})
							: undefined
					}
				>
					{extra ? formatDuration(extra.ms) : took}
					{!phone && extra && ` · ${formatCost(extra.cost)}`}
				</span>
				{chevron}
			</button>
		);
	}
	const last = index === steps.length - 1;
	const asking = review?.state === "asking";
	if (check.state !== "changes") {
		const failed = check.state === "failed";
		// 输入框上方的卡已经写明是谁、为什么
		const quiet = failed && last && asking;
		return (
			<button
				type="button"
				data-check={check.state}
				onClick={go}
				className={LINE}
			>
				<MoodFace
					face={face}
					size={22}
					mood={failed && !quiet ? "alert" : undefined}
					dim={!failed}
				/>
				<span
					className={`min-w-0 flex-1 truncate ${failed && !quiet ? "font-medium text-fg" : ""}`}
				>
					{quiet
						? t("crosscheck.failed")
						: failed
							? t("crosscheck.failedBy", {
									name,
									why: whyText(t, check.reason),
								})
							: t("crosscheck.unfinishedBy", { name })}
				</span>
				<span className="shrink-0 tabular-nums">{failed && took}</span>
				{chevron}
			</button>
		);
	}
	const items = check.verdict?.items ?? [];
	const count = items.length;
	const fates = items.map((_, k) => fateOf(steps, index, k));
	const fixed = fates.filter((f) => f === "fixed").length;
	const settled = steps
		.slice(index + 1)
		.some((s) => s.check?.state === "passed" || s.check?.state === "changes");
	const stuck = last && (asking || review?.state === "accepted");
	const shown = open ?? !(settled || stuck);
	const accepted = last && review?.state === "accepted" && (
		<p className="mt-2 flex min-h-8 items-center gap-2 px-1 text-[12.5px] text-muted">
			<Icon name="user" size={15} className="text-faint" />
			{t("crosscheck.acceptedLeft", { count })}
		</p>
	);
	if (!shown)
		return (
			<>
				<button
					type="button"
					data-check="changes"
					aria-expanded={false}
					onClick={() => setOpen(true)}
					className={LINE}
				>
					<MoodFace face={face} size={22} mood="back" />
					<span className="min-w-0 flex-1 truncate">
						{stuck
							? t("crosscheck.rechecked", { name, count })
							: fixed === count
								? t("crosscheck.returnedFixed", { name, count })
								: fixed
									? t("crosscheck.returnedSome", { name, count, n: fixed })
									: t("crosscheck.returnedOpen", { name, count })}
					</span>
					{chevron}
				</button>
				{accepted}
			</>
		);
	return (
		<>
			<section
				data-check="changes"
				className="mt-3 overflow-hidden rounded-lg border border-border bg-panel/60"
			>
				<header className="flex min-h-13 items-center gap-2.5 pr-2.5 pl-3">
					<MoodFace face={face} size={30} mood="back" />
					<h3 className="flex min-w-0 gap-2 font-semibold text-[14px]">
						<span className="truncate">{face.name}</span>
						<span className="shrink-0">
							{t(stuck ? "crosscheck.left" : "crosscheck.toFix", { count })}
						</span>
					</h3>
					<span className="min-w-0 flex-1 truncate text-faint text-xs tabular-nums">
						{!phone && took}
					</span>
					<Button variant="ghost" size="sm" onClick={go}>
						{t("crosscheck.process")}
					</Button>
					{(settled || stuck) && (
						<IconButton
							icon="chevronUp"
							label={t("crosscheck.fold")}
							box="sm"
							size={12}
							onClick={() => setOpen(false)}
						/>
					)}
				</header>
				<div className="border-border/70 border-t">
					<ReviewItems threadId={threadId} items={items} fates={fates} />
				</div>
			</section>
			{accepted}
		</>
	);
}
