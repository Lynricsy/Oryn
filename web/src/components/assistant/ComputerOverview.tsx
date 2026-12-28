/** Bot 的电脑「概览」：运行多久与规格、CPU / 内存曲线、最近 24 小时、详情。侧栏里一列，放大后两列。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { type BotComputer, bindingChoice } from "../../api/bot-queries";
import type { Orb, OrbState } from "../../api/client";
import { useOrbMetrics } from "../../api/queries";
import { useOrbTimeline } from "../../api/stats-queries";
import { botSettingsPath } from "../../lib/bots";
import {
	formatDateTime,
	formatOrbCpus,
	formatOrbMemory,
	formatRelative,
	formatUptime,
} from "../../lib/format";
import { TimelineStrip } from "../charts/TimelineStrip";
import { PAGE_PAD } from "../layout/page-width";
import { InfoBlock, InfoTag, OrbMetricTiles, Spec } from "../thread/info-parts";
import { KeyValue } from "../ui/data";
import { DockerBadge } from "../ui/OrbBadges";
import { LoadError, QueryState, Skeleton } from "../ui/QueryState";

const DAY = 24 * 3600_000;

/** 时间戳的相对写法，悬停给出绝对时间；没有时写「从未」。 */
function When({ ts }: { ts: number | undefined }): ReactNode {
	const { t } = useTranslation();
	if (!ts)
		return <span className="text-faint">{t("assistantComputer.never")}</span>;
	return <span title={formatDateTime(ts)}>{formatRelative(ts)}</span>;
}

export function ComputerOverview({
	botId,
	orbId,
	computer,
	orb,
	state,
	big,
}: {
	botId: string;
	orbId: string;
	computer: BotComputer;
	orb: Orb | undefined;
	state: OrbState | undefined;
	/** 放大成整页：两列 */
	big: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const metrics = useOrbMetrics(state === "deleted" ? undefined : orbId);
	// 按分钟对齐窗口，避免毫秒级 Date.now() 每次重进都击穿 timeline 缓存；实际终点在每次轮询时取 min(to, 现在)
	const [win] = useState(() => {
		const now = Math.floor(Date.now() / 60_000) * 60_000;
		return { from: now - DAY, to: now + DAY };
	});
	const timeline = useOrbTimeline(orbId, win.from, win.to);
	const samples = metrics.data?.samples ?? [];
	const changedAt = orb?.stateChangedAt;
	// 状态本身已经在标题下面，这里只写多久了
	const since =
		state === "ready" && changedAt
			? t("panel.uptime", {
					d: formatUptime(Date.now() - changedAt, i18n.language),
				})
			: (state === "frozen" || state === "stopped") && changedAt
				? t(`assistantComputer.${state}Since`, {
						when: formatRelative(changedAt),
					})
				: state
					? t(`orbState.${state}`)
					: "—";
	const versions = [
		orb?.orbdVersion && `orbd ${orb.orbdVersion}`,
		orb?.agentVersion && `agent ${orb.agentVersion}`,
	].filter(Boolean);
	const rows = [
		...(computer.binding && computer.binding !== "none"
			? [
					{
						key: "binding",
						label: t("assistantComputer.binding"),
						value: (
							<span className="inline-flex flex-wrap items-center gap-x-2">
								{t(`botComputer.choice.${bindingChoice(computer.binding)}`)}
								<Link
									to={botSettingsPath(botId)}
									className="text-accent-ink hover:underline"
								>
									{t("assistantComputer.changeBinding")}
								</Link>
							</span>
						),
					},
				]
			: []),
		{
			key: "tools",
			label: t("assistantComputer.tools"),
			value: computer.toolsReady ? (
				<InfoTag tone="ok">{t("assistantComputer.toolsReady")}</InfoTag>
			) : (
				<InfoTag tone="warn">{t("assistantComputer.toolsWaiting")}</InfoTag>
			),
		},
		{
			key: "agent",
			label: t("assistantComputer.lastAgent"),
			value: <When ts={orb?.lastAgentActivityAt} />,
		},
		{
			key: "user",
			label: t("assistantComputer.lastUser"),
			value: <When ts={orb?.lastUserInteractionAt} />,
		},
		...(orb
			? [
					{
						key: "created",
						label: t("assistantComputer.created"),
						value: formatDateTime(orb.createdAt),
					},
				]
			: []),
		// docker provider 不回填镜像名（生产上全是空串）：没有就不占一行
		...(orb?.image
			? [
					{
						key: "image",
						label: t("assistantComputer.image"),
						value: (
							<span className="break-all font-mono text-xs">{orb.image}</span>
						),
					},
				]
			: []),
		...(versions.length > 0
			? [
					{
						key: "versions",
						label: t("assistantComputer.versions"),
						value: (
							<span className="font-mono text-xs">{versions.join(" · ")}</span>
						),
					},
				]
			: []),
		{
			key: "id",
			label: t("assistantComputer.orbId"),
			value: <span className="break-all font-mono text-xs">{orbId}</span>,
		},
	];
	return (
		<div
			role="tabpanel"
			aria-label={t("assistantComputer.tabs.overview")}
			data-testid="computer-overview"
			className={
				big
					? `${PAGE_PAD} mx-auto grid w-full max-w-5xl grid-cols-[minmax(0,3fr)_minmax(0,2fr)] items-start gap-3`
					: "flex flex-col gap-2.5 px-3 pt-0.5 pb-4"
			}
		>
			<div className="flex min-w-0 flex-col gap-2.5">
				<InfoBlock>
					<div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
						<span className="font-semibold text-sm">{since}</span>
						<span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted text-xs leading-[18px]">
							{computer.providerName && (
								<Spec icon="hardDrives">{computer.providerName}</Spec>
							)}
							{computer.type && <Spec icon="box">{computer.type}</Spec>}
							{orb && <Spec icon="cpu">{formatOrbCpus(orb.cpus)}</Spec>}
							{/* 内存总量在下面的读数里；没在跑时没有读数，写在这里 */}
							{orb && state !== "ready" && (
								<Spec icon="memory">{formatOrbMemory(orb.memoryMB)}</Spec>
							)}
							{orb?.nestedDocker && <DockerBadge />}
						</span>
					</div>
					{state === "failed" && orb?.failureReason && (
						<p className="mt-2 text-err text-xs [overflow-wrap:anywhere]">
							{orb.failureReason}
						</p>
					)}
				</InfoBlock>
				<LoadError query={metrics} />
				{state === "ready" && !(metrics.error && !metrics.data) && (
					<OrbMetricTiles samples={samples} />
				)}
				<InfoBlock icon="clock" title={t("assistantComputer.timeline")}>
					<div className="mt-3">
						<QueryState
							query={timeline}
							skeleton={<Skeleton variant="block" height={48} />}
						>
							{(data) => (
								<TimelineStrip
									ariaLabel={t("assistantComputer.timeline")}
									from={data.from}
									to={data.to}
									segments={data.segments}
								/>
							)}
						</QueryState>
					</div>
				</InfoBlock>
			</div>
			<InfoBlock icon="info" title={t("assistantComputer.details")}>
				<div className="mt-3">
					<KeyValue rows={rows} />
				</div>
			</InfoBlock>
		</div>
	);
}
