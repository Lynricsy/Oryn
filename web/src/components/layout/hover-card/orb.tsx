/**
 * 悬停卡片里的 orb：线程 / Bot 给它那台的状态与此刻占用，项目 / 空间给台数与合计占用
 * （各台的最新采样由 provider 总览一次带回，不逐台取）。
 * 采样只在 orb 就绪时取，取数期间先占好位置。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Orb } from "../../../api/client";
import {
	useLiveOrbs,
	useOrbMetrics,
	useProvidersOverview,
} from "../../../api/queries";
import {
	cpuShare,
	formatCpus,
	formatMemoryMB,
	formatPercent,
} from "../../../lib/format";
import { orbStatus, useShownOrb } from "../../../lib/orb-status";
import { useIndex } from "../../../state/stores";
import { Meter, thresholdTone } from "../../ui/data";
import { OrbBead } from "../../ui/OrbBead";

/** 还没取到（或取不到）时的占位。 */
const PENDING = "—";

function Load({
	label,
	percent,
	children,
}: {
	label: string;
	/** 占上限的百分比；没有上限时省略，只写读数 */
	percent: number | undefined;
	children: ReactNode;
}): ReactNode {
	return (
		<>
			<span className="text-faint">{label}</span>
			{percent === undefined ? (
				<span />
			) : (
				<Meter
					value={percent}
					tone={thresholdTone(percent)}
					label={label}
					track="bg-fg/10"
				/>
			)}
			<span className="text-right tabular-nums">{children}</span>
		</>
	);
}

export function OrbLoad({
	orbId,
	threadId,
}: {
	orbId: string;
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const orb = useShownOrb(useLiveOrbs().find((o) => o.id === orbId));
	const shared = useIndex(
		(s) =>
			Object.values(s.threads).filter(
				(th) => th.orbId === orbId && th.id !== threadId && !th.archivedAt,
			).length,
	);
	const ready = orb?.state === "ready";
	const metrics = useOrbMetrics(ready ? orbId : undefined);
	const last = ready ? metrics.data?.samples.at(-1) : undefined;
	if (!orb) return PENDING;
	const { failed, label } = orbStatus(orb, t);
	const cpu = last && cpuShare(last);
	const memLimit = last?.memLimitMB || orb.memoryMB;
	return (
		<span className="flex flex-col gap-1">
			<span className="flex min-w-0 items-center gap-1.5">
				<OrbBead state={orb.state} size={12} />
				<span className="min-w-0 truncate tabular-nums">
					<span className={failed ? "text-err" : ""}>{label}</span>
					{last &&
						` · ${t("hoverCard.disk", { size: formatMemoryMB(last.diskUsedMB) })}`}
					{shared > 0 && ` · ${t("hoverCard.orbShared", { count: shared })}`}
				</span>
			</span>
			{ready && (
				<span className="grid grid-cols-[max-content_minmax(0,1fr)_max-content] items-center gap-x-2 text-2xs leading-4">
					<Load label={t("panel.cpu")} percent={cpu ?? 0}>
						{cpu === undefined ? PENDING : formatPercent(cpu)}
					</Load>
					<Load
						label={t("panel.memory")}
						percent={
							memLimit > 0
								? ((last?.memUsedMB ?? 0) / memLimit) * 100
								: undefined
						}
					>
						{last
							? formatMemoryMB(last.memUsedMB) +
								(memLimit > 0 ? ` / ${formatMemoryMB(memLimit)}` : "")
							: PENDING}
					</Load>
				</span>
			)}
		</span>
	);
}

/** 不占机器的状态：停机的只剩磁盘，失败与删除的已经没有实例。 */
const GONE: ReadonlySet<Orb["state"]> = new Set([
	"stopping",
	"stopped",
	"deleting",
	"deleted",
	"failed",
]);

/** 还占着机器的 orb（在跑或冻结）。 */
export function useCardOrbs(match: (orb: Orb) => boolean): Orb[] {
	return useLiveOrbs().filter((o) => !GONE.has(o.state) && match(o));
}

export function OrbTotals({ orbs }: { orbs: readonly Orb[] }): ReactNode {
	const { t } = useTranslation();
	const providers = useProvidersOverview().data?.providers;
	const frozen = orbs.filter((o) => o.state === "frozen").length;
	const running = orbs.length - frozen;
	const ready = new Set(
		orbs.filter((o) => o.state === "ready").map((o) => o.id),
	);
	let sampled = false;
	let cpuPct = 0;
	let memMB = 0;
	for (const p of providers ?? [])
		for (const o of p.orbItems) {
			if (!o.latestSample || !ready.has(o.id)) continue;
			sampled = true;
			cpuPct += o.latestSample.cpuPct;
			memMB += o.latestSample.memUsedMB;
		}
	return (
		<span className="flex flex-col tabular-nums">
			<span>
				{[
					running > 0 && t("hoverCard.orbRunning", { count: running }),
					frozen > 0 && t("hoverCard.orbFrozen", { count: frozen }),
				]
					.filter((p) => p !== false)
					.join(" · ")}
			</span>
			{/* 只写实际用量：不限资源的 orb 上限是整台宿主机，加起来会重复计 */}
			{ready.size > 0 && (
				<span className="text-muted">
					{sampled
						? t("hoverCard.orbTotals", {
								cores: t("panel.cores", { n: formatCpus(cpuPct / 100) }),
								memory: formatMemoryMB(memMB),
							})
						: PENDING}
				</span>
			)}
		</span>
	);
}
