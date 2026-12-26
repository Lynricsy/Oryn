/**
 * 守门人确认卡（M42）：Bot 想在 Oryn 之外执行的动作需要主人批准。卡面字段由控制面算好（`lib/gate-card.ts`），
 * 这里只负责排版：动作与理由、警示标签、受众与来源、触发来源、等待时长、参数全文，以及按帧顺序的选项。
 * 正文可滚动，选项固定在卡底，长参数不会把按钮挤出视口。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatUptime } from "../../lib/format";
import {
	formatGateArgs,
	type GateCard,
	type GateOptionKind,
	type GateTarget,
	gateOptionKind,
	gateOptions,
} from "../../lib/gate-card";
import { localizeGateReason } from "../../lib/gate-reason";
import type { ExtensionUiRequestOf } from "../../omp/types";
import { CodeBlock } from "../markdown/Markdown";
import { CardScroll } from "../ui/CardScroll";
import { Badge } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";

const OPTION =
	"flex w-full items-start gap-2.5 rounded-lg border border-border bg-panel/60 px-3 py-2 text-left text-sm transition-colors duration-150 hover:bg-hover";

const OPTION_ICON: Record<GateOptionKind, IconName> = {
	approve: "check",
	remember: "note",
	deny: "xCircle",
	other: "circle",
};

/** 每 30 秒刷新一次的当前时间（等待时长只精确到分钟）。 */
function useNow(): number {
	const [now, setNow] = useState(Date.now);
	useEffect(() => {
		const timer = setInterval(() => setNow(Date.now()), 30_000);
		return () => clearInterval(timer);
	}, []);
	return now;
}

/** 等待时长：不到一分钟写「刚刚」，否则取最大单位（分钟 / 小时 / 天）。 */
function useWaited(createdAt: number | undefined): string | null {
	const { t, i18n } = useTranslation();
	const now = useNow();
	if (!createdAt) return null;
	const ms = Math.max(0, now - createdAt);
	if (ms < 60_000) return t("ui.gate.waitedJustNow");
	return formatUptime(ms, i18n.language);
}

function Row({
	icon,
	label,
	children,
}: {
	icon: IconName;
	label: string;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="contents">
			<dt className="flex items-center gap-1.5 whitespace-nowrap text-faint">
				<Icon name={icon} size={12} aria-hidden className="shrink-0" />
				{label}
			</dt>
			<dd className="m-0 min-w-0 break-words text-fg">{children}</dd>
		</div>
	);
}

function TargetChip({ target }: { target: GateTarget }): ReactNode {
	const { t } = useTranslation();
	const tags = [
		t(target.internal ? "ui.gate.internal" : "ui.gate.external"),
		target.new ? t("ui.gate.newAddress") : null,
		target.source ? t(`ui.gate.source.${target.source}`) : null,
	].filter(Boolean);
	return (
		<li className="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
			<span className="min-w-0 font-mono text-2xs text-fg [overflow-wrap:anywhere]">
				{target.value}
			</span>
			<span className="text-2xs text-faint">{tags.join(" · ")}</span>
		</li>
	);
}

/** 卡面正文（可滚动）。 */
function GateDetails({ card }: { card: GateCard }): ReactNode {
	const { t } = useTranslation();
	const waited = useWaited(card.createdAt);
	const what = card.actionDescription ?? card.target;
	const args = card.args ? formatGateArgs(card.args) : null;
	const aud = card.audience;
	const trig = card.trigger;
	const trigger =
		trig?.kind === "owner"
			? t("ui.gate.trigger.owner")
			: trig?.kind === "schedule"
				? t("ui.gate.trigger.schedule", {
						name: trig.scheduleName ?? trig.scheduleId ?? "?",
					})
				: trig?.kind === "automatic"
					? trig.label
						? t("ui.gate.trigger.automaticLabel", { label: trig.label })
						: t("ui.gate.trigger.automatic")
					: null;
	const hasBadges = card.floor || card.warnings.length > 0;
	// 确定性路径的英文理由换成本地文案；参数太长的说明卡面另有提示，不再附在理由后
	const reason = localizeGateReason(t, card, { argsNote: false });
	return (
		<div className="flex flex-col gap-3">
			<div className="flex flex-col gap-1">
				{what && (
					<h4
						data-gate-what=""
						className="m-0 break-words font-medium text-sm text-fg leading-snug"
					>
						{what}
					</h4>
				)}
				{reason && (
					<p
						data-gate-reason=""
						className="m-0 whitespace-pre-wrap break-words text-muted text-xs leading-relaxed"
					>
						{reason}
					</p>
				)}
			</div>
			{hasBadges && (
				<div data-gate-badges="" className="flex flex-wrap gap-1">
					{card.floor && (
						<Badge tone="warn" icon="gavel">
							{t("ui.gate.floor", {
								category: t(`ui.gate.floorKind.${card.floor}`),
							})}
						</Badge>
					)}
					{card.warnings.map((w) => (
						<Badge key={w} tone="warn" icon="alert">
							{w === "over_quota" && card.quota
								? t("ui.gate.warning.over_quota_kind", {
										quota: t(`ui.gate.quota.${card.quota}`),
									})
								: t(`ui.gate.warning.${w}`)}
						</Badge>
					))}
				</div>
			)}
			{card.reviewError && (
				<p className="m-0 flex items-start gap-1.5 text-muted text-xs">
					<Icon
						name="info"
						size={13}
						aria-hidden
						className="mt-px shrink-0 text-faint"
					/>
					<span className="min-w-0 break-words">
						{t("ui.gate.reviewError", { error: card.reviewError })}
					</span>
				</p>
			)}
			<dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-xs">
				{card.target && (
					<Row
						icon="wrench"
						label={t(
							card.surface === "oryn"
								? "ui.gate.surface.oryn"
								: "ui.gate.surface.mcp",
						)}
					>
						<code className="font-mono text-2xs [overflow-wrap:anywhere]">
							{card.target}
						</code>
					</Row>
				)}
				{aud && aud.recipients > 0 && (
					<Row icon="envelope" label={t("ui.gate.audience")}>
						<span data-gate-audience="">
							{[
								t("ui.gate.recipients", { count: aud.recipients }),
								aud.internal > 0
									? t("ui.gate.internalCount", { count: aud.internal })
									: null,
								aud.external > 0
									? t("ui.gate.externalCount", { count: aud.external })
									: null,
								aud.new > 0 ? t("ui.gate.newCount", { count: aud.new }) : null,
							]
								.filter(Boolean)
								.join(" · ")}
						</span>
					</Row>
				)}
				{card.whoSeesIt && (
					<Row icon="eye" label={t("ui.gate.whoSeesIt")}>
						{card.whoSeesIt}
					</Row>
				)}
				{card.targets.length > 0 && (
					<Row icon="target" label={t("ui.gate.targets")}>
						<ul className="m-0 flex list-none flex-col gap-0.5 p-0">
							{card.targets.map((tg) => (
								<TargetChip key={`${tg.kind}:${tg.value}`} target={tg} />
							))}
						</ul>
					</Row>
				)}
				{card.sources.length > 0 && (
					<Row icon="tag" label={t("ui.gate.sources")}>
						<span data-gate-sources="">
							{card.sources
								.map(([s, n]) =>
									t("ui.gate.sourceCount", {
										source: t(`ui.gate.source.${s}`),
										n,
									}),
								)
								.join(" · ")}
						</span>
					</Row>
				)}
				{trigger && (
					<Row icon="bolt" label={t("ui.gate.triggerLabel")}>
						<span data-gate-trigger="">{trigger}</span>
					</Row>
				)}
				{waited && (
					<Row icon="hourglass" label={t("ui.gate.waitedLabel")}>
						<span className="tabular-nums">{waited}</span>
					</Row>
				)}
			</dl>
			{card.argsTruncated && (
				<p
					data-gate-truncated=""
					className="m-0 flex items-start gap-1.5 text-warn-ink text-xs"
				>
					<Icon name="alert" size={13} aria-hidden className="mt-px shrink-0" />
					<span>{t("ui.gate.argsTruncated")}</span>
				</p>
			)}
			{args && (
				<details className="group text-xs">
					<summary className="flex cursor-pointer list-none items-center gap-1 text-muted hover:text-fg">
						<Icon
							name="chevronRight"
							size={12}
							aria-hidden
							className="transition-transform duration-150 group-open:rotate-90"
						/>
						{t("ui.gate.args")}
					</summary>
					<div className="[&_.md-code]:mb-0 [&_pre]:max-h-72 [&_pre]:overflow-y-auto [&_pre]:whitespace-pre-wrap [&_pre]:[overflow-wrap:anywhere]">
						<CodeBlock code={args.text} lang={args.json ? "json" : null} />
					</div>
				</details>
			)}
		</div>
	);
}

/** 守门人卡：正文滚动、选项固定在卡底。按钮显示本地化文案，作答值仍是原选项文字。 */
export function GateReviewBody({
	req,
	card,
	answer,
}: {
	req: ExtensionUiRequestOf<"select">;
	card: GateCard;
	answer: (value: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const options = gateOptions(card, req.options);
	return (
		<>
			<CardScroll>
				<GateDetails card={card} />
			</CardScroll>
			<div
				data-gate-options=""
				className="flex shrink-0 flex-col gap-1.5 border-[var(--glass-line)] border-t px-4 py-2.5"
			>
				{options.map((opt) => {
					const kind = gateOptionKind(card, opt);
					return (
						<button
							key={opt}
							type="button"
							data-gate-option={kind}
							className={OPTION}
							onClick={() => answer(opt)}
						>
							<Icon
								name={OPTION_ICON[kind]}
								size={14}
								aria-hidden
								className="mt-0.5 shrink-0 text-muted"
							/>
							<span className="min-w-0 flex-1">
								<span className="block font-medium text-fg">
									{kind === "other" ? opt : t(`ui.gate.option.${kind}`)}
								</span>
								{kind === "remember" && (
									<>
										<span className="mt-0.5 block whitespace-pre-wrap break-words text-muted text-xs">
											{t("ui.gate.rememberQuote", { text: opt })}
										</span>
										<span className="mt-0.5 block text-2xs text-faint">
											{t(
												card.rememberSchedule
													? "ui.gate.rememberSchedule"
													: "ui.gate.rememberGlobal",
											)}
										</span>
									</>
								)}
							</span>
						</button>
					);
				})}
			</div>
		</>
	);
}
