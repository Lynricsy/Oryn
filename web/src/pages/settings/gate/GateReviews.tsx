/**
 * 守门人设置 → 最近审查记录（M42，`GET assistant/gate/reviews`，从新到旧、游标分页、可按结果筛选）。
 * 每条：时间、工具（面 + 目标）、结果、判定路径（本地化）、动作描述与理由（确定性路径的英文理由经 `localizeGateReason`
 * 本地化，判官理由照原样），可展开看参数摘要（至多 4 KiB）；「打开对话」跳到原对话。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	GATE_OUTCOMES,
	type GateOutcome,
	type GateReview,
	useGateReviews,
} from "../../../api/gate-queries";
import { CodeBlock } from "../../../components/markdown/Markdown";
import { GroupNote } from "../../../components/settings/agent-config-ui";
import { Badge, type Tone } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import {
	Button,
	ErrorText,
	Select,
	Spinner,
} from "../../../components/ui/primitives";
import { formatDateTime } from "../../../lib/format";
import { formatGateArgs } from "../../../lib/gate-card";
import { localizeGateReason } from "../../../lib/gate-reason";

const OUTCOME_TONE: Record<GateOutcome, Tone> = {
	allowed: "ok",
	skipped: "ok",
	approved: "ok",
	blocked: "warn",
	refused: "warn",
	denied: "warn",
	failed: "err",
	carded: "accent",
	queued: "neutral",
	expired: "neutral",
};

/** 已知的判定路径（其它原样显示）。 */
const PATHS: Record<string, true> = {
	allow_mode: true,
	tool_deny: true,
	floor: true,
	quota: true,
	cooldown: true,
	tool_ask: true,
	tool_allow: true,
	skipped: true,
	retry_allowed: true,
	insisted: true,
	stage1: true,
	stage2: true,
	ask_mode: true,
	review_failed: true,
};

export function GateReviews(): ReactNode {
	const { t } = useTranslation();
	const [outcome, setOutcome] = useState<GateOutcome | "all">("all");
	const reviews = useGateReviews(outcome === "all" ? undefined : outcome);
	const items = reviews.data?.pages.flatMap((p) => p.items) ?? [];
	return (
		<section
			aria-labelledby="gate-reviews-title"
			className="flex flex-col gap-1.5"
		>
			<header className="flex min-h-[22px] flex-wrap items-center gap-2.5 px-1.5">
				<h3
					id="gate-reviews-title"
					className="min-w-0 flex-1 truncate font-semibold text-[12.5px] text-muted"
				>
					{t("gateSettings.reviews.title")}
				</h3>
				<Select<GateOutcome | "all">
					size="sm"
					className="w-36"
					aria-label={t("gateSettings.reviews.filter")}
					data-gate-outcome-filter=""
					value={outcome}
					options={[
						{ value: "all", label: t("gateSettings.reviews.all") },
						...GATE_OUTCOMES.map((o) => ({
							value: o,
							label: t(`gateSettings.reviews.outcome.${o}`),
						})),
					]}
					onChange={setOutcome}
				/>
			</header>
			{reviews.isError ? (
				<ErrorText error={reviews.error} />
			) : reviews.isPending ? (
				<Spinner />
			) : items.length === 0 ? (
				<div className="glass rounded-[22px] px-4 py-3.5 text-[12.5px] text-muted">
					{t(
						outcome === "all"
							? "gateSettings.reviews.empty"
							: "gateSettings.reviews.emptyFiltered",
					)}
				</div>
			) : (
				<ul
					data-testid="gate-reviews"
					className="glass divide-y divide-border overflow-hidden rounded-[22px]"
				>
					{items.map((r) => (
						<ReviewRow key={r.id} review={r} />
					))}
				</ul>
			)}
			{reviews.hasNextPage && (
				<div className="flex justify-center">
					<Button
						size="sm"
						variant="ghost"
						disabled={reviews.isFetchingNextPage}
						onClick={() => void reviews.fetchNextPage()}
					>
						{reviews.isFetchingNextPage ? (
							<Spinner />
						) : (
							t("gateSettings.reviews.more")
						)}
					</Button>
				</div>
			)}
			<GroupNote>{t("gateSettings.reviews.hint")}</GroupNote>
		</section>
	);
}

function ReviewRow({ review: r }: { review: GateReview }): ReactNode {
	const { t } = useTranslation();
	const reason = localizeGateReason(t, r);
	const args = r.args ? formatGateArgs(r.args) : null;
	return (
		<li data-gate-review={r.id} className="flex flex-col gap-1.5 px-4 py-3">
			<div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs">
				<Badge tone={OUTCOME_TONE[r.outcome]}>
					{t(`gateSettings.reviews.outcome.${r.outcome}`)}
				</Badge>
				<code className="min-w-0 font-mono text-2xs text-fg [overflow-wrap:anywhere]">
					{r.target}
				</code>
				<span className="text-faint">{t(`ui.gate.surface.${r.surface}`)}</span>
				<span className="ml-auto shrink-0 text-faint tabular-nums">
					<time dateTime={new Date(r.createdAt).toISOString()}>
						{formatDateTime(r.createdAt)}
					</time>
				</span>
			</div>
			{r.actionDescription && (
				<p className="m-0 break-words font-medium text-[13.5px] text-fg leading-snug">
					{r.actionDescription}
				</p>
			)}
			{reason && (
				<p
					data-gate-review-reason=""
					className="m-0 whitespace-pre-wrap break-words text-muted text-xs leading-relaxed"
				>
					{reason}
				</p>
			)}
			<div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-faint text-xs">
				<span data-gate-path={r.path}>
					{Object.hasOwn(PATHS, r.path)
						? t(`gateSettings.reviews.path.${r.path as "floor"}`)
						: r.path}
					{r.floor && ` · ${t(`ui.gate.floorKind.${r.floor as "financial"}`)}`}
					{r.quota && ` · ${t(`ui.gate.quota.${r.quota as "hourly"}`)}`}
				</span>
				{r.stage > 0 && (
					<span className="tabular-nums">
						{t("gateSettings.reviews.latency", {
							s: (r.latencyMs / 1000).toFixed(1),
						})}
					</span>
				)}
				{r.recipients > 0 && (
					<span>
						{t("ui.gate.recipients", { count: r.recipients })}
						{r.newRecipients > 0 &&
							` · ${t("ui.gate.newCount", { count: r.newRecipients })}`}
					</span>
				)}
				{r.threadId && (
					<Link
						to={`/t/${r.threadId}`}
						data-gate-thread=""
						className="inline-flex items-center gap-1 text-accent-ink underline-offset-2 hover:underline"
					>
						{t("gateSettings.reviews.openThread")}
						<Icon name="arrowUpRight" size={12} aria-hidden />
					</Link>
				)}
			</div>
			{args && (
				<details className="group text-xs">
					<summary className="flex cursor-pointer list-none items-center gap-1 text-muted hover:text-fg">
						<Icon
							name="chevronRight"
							size={12}
							aria-hidden
							className="transition-transform duration-150 group-open:rotate-90"
						/>
						{t("gateSettings.reviews.args")}
						{r.argsTruncated && (
							<span className="text-faint">
								{t("gateSettings.reviews.argsTruncated")}
							</span>
						)}
					</summary>
					<div className="[&_.md-code]:mb-0 [&_pre]:max-h-60 [&_pre]:overflow-y-auto [&_pre]:whitespace-pre-wrap [&_pre]:[overflow-wrap:anywhere]">
						<CodeBlock code={args.text} lang={args.json ? "json" : null} />
					</div>
				</details>
			)}
		</li>
	);
}
