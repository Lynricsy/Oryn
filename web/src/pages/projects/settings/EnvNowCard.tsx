/**
 * 项目设置「环境」的「现在」卡：上次初始化、快照、预热各是什么情况，下面每种规格一行写清能不能直接启动。
 * 随后台进展更新：池 orb 取实时 orb 索引；快照在本项目 orb 的推送后失效，在建、预热、预构建等待期间另有低频兜底刷新。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	api,
	type Orb,
	type Project,
	type Schemas,
	unwrap,
} from "../../../api/client";
import {
	qk,
	useLiveOrbs,
	useOrbs,
	useProjectSnapshots,
	useProviders,
} from "../../../api/queries";
import { useAsync } from "../../../components/settings/useAsync";
import { Badge, Card } from "../../../components/ui/data";
import { InfoTip } from "../../../components/ui/InfoTip";
import { Icon } from "../../../components/ui/icons";
import {
	ErrorText,
	IconButton,
	Menu,
	Spinner,
} from "../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { confirmAction } from "../../../lib/confirm";
import { formatBytes, formatRelative } from "../../../lib/format";
import { indexStore } from "../../../state/stores";
import type { SetupOrb } from "../project-orbs";
import { type EnvRow, envRows } from "./env-rows";

type Snapshot = Schemas["ProjectSnapshot"];

/** 已知的退役原因（契约里列出的全部取值）；其余原样显示。 */
const RETIRE_REASONS = [
	"config_changed",
	"setup_changed",
	"expired",
	"image_missing",
	"refresh_failed",
	"depth",
	"superseded",
	"quota",
	"manual",
	"project_deleted",
	"provider_removed",
] as const;
type RetireReason = (typeof RETIRE_REASONS)[number];

/** 一次状态迁移常连着几条推送：窗口内只刷新一次快照表。 */
export const PUSH_REFRESH_WINDOW_MS = 300;

/** orb 在这些状态下跑 setup / 拍快照：同状态的旁注推送（快照 building / ready / failed）也可能改变快照表。 */
const SETUP_STATES: Partial<Record<Orb["state"], true>> = {
	connecting: true,
	setting_up: true,
	resuming: true,
};

/**
 * 本项目 orb 的 WS 推送 → 失效快照表。快照发布进展（building / ready / failed）在服务端会给来源 orb 写旁注并推送，
 * 但推送本身不带快照；所以在「状态或池变化」「orb 正在 setup / 预热 / 预构建」「表里有在建快照或在建预构建」时刷新，其余（就绪 orb 的
 * 桌面、服务等推送）不打扰。订阅随卡片卸载而解除。
 */
function useSnapshotRefreshOnPush(projectId: string, building: boolean): void {
	const qc = useQueryClient();
	const buildingRef = useRef(building);
	useEffect(() => {
		buildingRef.current = building;
	}, [building]);
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const unsub = indexStore.subscribe((s, prev) => {
			if (s.orbs === prev.orbs || timer !== undefined) return;
			const relevant = Object.values(s.orbs).some((o) => {
				const p = prev.orbs[o.id];
				if (o === p || o.projectId !== projectId) return false;
				return (
					!p ||
					p.state !== o.state ||
					p.pool !== o.pool ||
					buildingRef.current ||
					SETUP_STATES[o.state] ||
					o.pool === "warming" ||
					o.pool === "prebuild"
				);
			});
			if (!relevant) return;
			timer = setTimeout(() => {
				timer = undefined;
				void qc.invalidateQueries({
					queryKey: qk.projectSnapshots(projectId),
				});
			}, PUSH_REFRESH_WINDOW_MS);
		});
		return () => {
			unsub();
			clearTimeout(timer);
		};
	}, [projectId, qc]);
}

/** 距下次开建不到这么久（或已过点、等下一轮对账）就写「马上」，免得显示「此刻」「1 分钟前」。 */
const SOON_MS = 60_000;

/** 初始化跑了多久：只到秒，不足一秒算一秒。 */
function tookText(t: TFunction, ms: number): string {
	const s = Math.max(1, Math.round(ms / 1000));
	return s < 60
		? t("envNow.seconds", { s })
		: t("envNow.minutes", { m: Math.floor(s / 60), s: s % 60 });
}

function reasonText(t: TFunction, s: Snapshot): string {
	const r = s.retireReason ?? "";
	return RETIRE_REASONS.includes(r as RetireReason)
		? t(`envNow.reason.${r as RetireReason}`)
		: r;
}

/** 一格：名字、大字、下面一句。`value` 没有 = 还没读到。 */
function Cell({
	testId,
	label,
	tip,
	value,
	tone = "",
	children,
}: {
	testId: string;
	label: string;
	tip?: string | undefined;
	value: string | undefined;
	tone?: string;
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-testid={testId}
			className="flex min-w-0 flex-col gap-0.5 px-3 py-2"
		>
			<span className="flex items-center gap-1 text-muted text-xs">
				{label}
				{tip && (
					<InfoTip label={t("settingRow.about", { title: label })}>
						{tip}
					</InfoTip>
				)}
			</span>
			{value === undefined ? (
				<Skeleton variant="text" count={2} />
			) : (
				<>
					<span
						className={`font-semibold text-[22px] leading-7 tracking-tight tabular-nums max-sm:text-lg ${tone}`}
					>
						{value}
					</span>
					<span className="flex flex-wrap gap-x-2 text-faint text-xs tabular-nums">
						{children}
					</span>
				</>
			)}
		</div>
	);
}

function RowState({ row, used }: { row: EnvRow; used: boolean }): ReactNode {
	const { t } = useTranslation();
	if (row.ready)
		return used ? (
			<Badge tone="ok" icon="checkCircle">
				{t("envNow.row.ready")}
			</Badge>
		) : (
			<Badge>{t("envNow.row.unused")}</Badge>
		);
	if (row.building)
		return (
			<Badge tone="accent">
				<span className="inline-flex items-center gap-1">
					<Spinner size={9} />
					{t("envNow.row.building")}
				</span>
			</Badge>
		);
	return <Badge>{t("envNow.row.cold")}</Badge>;
}

/** 行尾：接下来什么时候动；没有安排时写这份是什么时候做的。 */
function nextText(t: TFunction, row: EnvRow, now: number): string {
	const { ready, prebuild: p } = row;
	if (row.building) return ready ? t("envNow.row.updating") : "";
	if (p?.nextAt !== undefined && p.state !== "idle") {
		const kind = p.state === "backoff" ? "retry" : ready ? "update" : "build";
		return p.nextAt - now < SOON_MS
			? t(`envNow.row.soon.${kind}`)
			: t(`envNow.row.next.${kind}`, { when: formatRelative(p.nextAt, now) });
	}
	return ready
		? t("envNow.row.made", {
				ago: formatRelative(ready.readyAt ?? ready.createdAt, now),
			})
		: "";
}

function SnapshotRow({
	row,
	used,
	provider,
}: {
	row: EnvRow;
	used: boolean;
	/** 不止一个节点时才写节点名 */
	provider: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { ready, prebuild } = row;
	const next = nextText(t, row, Date.now());
	const commit = ready?.baseCommit ?? prebuild?.targetCommit;
	return (
		<li
			data-env-row={row.key}
			title={
				commit
					? t("envNow.row.commit", { commit: commit.slice(0, 7) })
					: undefined
			}
			className="flex flex-col py-1.5 text-sm not-first:border-border not-first:border-t"
		>
			<div className="flex min-h-8 items-center gap-3">
				<span className="w-16 shrink-0 break-words font-medium font-mono text-xs sm:w-24">
					{row.type}
					{provider && (
						<span className="block font-normal text-faint">{row.provider}</span>
					)}
				</span>
				<RowState row={row} used={used} />
				<span className="flex-1 whitespace-nowrap text-muted text-xs tabular-nums">
					{ready && (
						<>
							{ready.sizeBytes !== undefined && formatBytes(ready.sizeBytes)}
							<span className="max-sm:hidden">
								{ready.sizeBytes !== undefined && t("envNow.comma")}
								{t("envNow.row.uses", { count: ready.useCount })}
							</span>
						</>
					)}
				</span>
				<span className="min-w-0 text-right text-faint text-xs tabular-nums">
					{next}
				</span>
			</div>
			{prebuild?.state === "backoff" && prebuild.lastError && (
				<p className="break-words pb-1 text-warn-ink text-xs sm:pl-27">
					{t(ready ? "envNow.row.updateFailed" : "envNow.row.buildFailed", {
						error: prebuild.lastError,
					})}
				</p>
			)}
		</li>
	);
}

/** 不用了的快照：收着，点开是每份的规格、为什么不用了、多大。 */
function Retired({ list }: { list: readonly Snapshot[] }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const id = useId();
	return (
		<div className="border-border border-t pt-1">
			<button
				type="button"
				aria-expanded={open}
				aria-controls={id}
				onClick={() => setOpen((v) => !v)}
				className="flex min-h-9 items-center gap-1.5 rounded-md text-muted text-xs transition-colors duration-150 hover:text-fg"
			>
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className={`transition-transform duration-150 ${open ? "rotate-90" : ""}`}
				/>
				{t("envNow.retired", { count: list.length })}
			</button>
			<ul
				id={id}
				hidden={!open}
				data-testid="snapshots-retired"
				className="pb-1 pl-[18px]"
			>
				{list.map((s) => (
					<li
						key={s.id}
						data-snapshot={s.id}
						className="flex items-baseline gap-3 py-1 text-muted text-xs tabular-nums"
					>
						<span className="w-16 shrink-0 break-words font-mono">
							{s.type}
						</span>
						<span className="min-w-0 flex-1 break-words">
							{reasonText(t, s)}
						</span>
						{s.sizeBytes !== undefined && (
							<span className="shrink-0 text-faint">
								{formatBytes(s.sizeBytes)}
							</span>
						)}
					</li>
				))}
			</ul>
		</div>
	);
}

const inPool = (o: Orb, projectId: string) =>
	o.projectId === projectId && o.state !== "deleted" && o.state !== "deleting";

/** 「现在」：上次初始化、快照、预热，和每种规格的快照。 */
export function EnvNowCard({
	project,
	setup,
}: {
	project: Project;
	/** 最近一次初始化所在的 orb */
	setup: SetupOrb | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const orbList = useOrbs();
	const providers = useProviders().data?.providers;
	const pool = useLiveOrbs().filter((o) => inPool(o, project.id));
	const idle = pool.filter((o) => o.pool === "idle");
	const warming = pool.filter((o) => o.pool === "warming").length;
	const snaps = useProjectSnapshots(project.id, warming > 0);
	const clear = useAsync();
	const list = snaps.data?.snapshots ?? [];
	const ready = list.filter((s) => s.state === "ready");
	const retired = list.filter((s) => s.state === "retired");
	const rows = envRows(list, snaps.data?.prebuilds ?? [], (id, type) => {
		const i =
			providers
				?.find((p) => p.id === id)
				?.orbTypes.findIndex((o) => o.name === type) ?? -1;
		return i < 0 ? Number.MAX_SAFE_INTEGER : i;
	});
	const building = rows.some((r) => r.building);
	useSnapshotRefreshOnPush(project.id, building);
	const manyProviders = new Set(rows.map((r) => r.providerId)).size > 1;
	const run = setup?.lastSetup;
	const thread = setup?.threadIds[0];
	const clearAll = async () => {
		const sure = await confirmAction({
			title: t("envNow.clearConfirm", { name: project.name }),
			body: t("envNow.clearConfirmBody"),
			action: t("common.clear"),
			danger: true,
		});
		if (!sure) return;
		void clear.run(async () => {
			await unwrap(
				api.DELETE("/api/v1/projects/{id}/snapshots", {
					params: { path: { id: project.id } },
				}),
			);
			await qc.invalidateQueries({ queryKey: qk.projectSnapshots(project.id) });
		});
	};
	const size = ready.reduce((n, s) => n + (s.sizeBytes ?? 0), 0);
	return (
		<Card
			title={t("envNow.title")}
			icon="bolt"
			action={
				ready.length > 0 && (
					<Menu
						trigger={(p) => (
							<IconButton
								icon="more"
								box="sm"
								label={t("envNow.more")}
								pending={clear.busy}
								{...p}
							/>
						)}
						items={[
							{
								key: "clear",
								icon: "trash",
								label: t("envNow.clear"),
								danger: true,
								onSelect: () => void clearAll(),
							},
						]}
					/>
				)
			}
		>
			<div data-testid="env-now" className="flex flex-col">
				<div className="-mx-3 grid grid-cols-3 divide-x divide-border border-border border-b pb-1">
					<Cell
						testId="env-setup"
						label={t("envNow.setup")}
						value={
							run
								? run.ok
									? run.setupRan
										? tookText(t, run.durationMs)
										: t("envNow.skipped")
									: t("env.failed")
								: orbList.data
									? t("envNow.never")
									: orbList.error
										? "—"
										: undefined
						}
						tone={run && !run.ok ? "text-err" : ""}
					>
						{run && formatRelative(run.finishedAt)}
						{thread && (
							<Link
								to={`/t/${thread}`}
								className="tap relative text-accent-ink hover:underline"
							>
								{t("envNow.thread")}
							</Link>
						)}
					</Cell>
					<Cell
						testId="env-snapshots"
						label={t("envNow.snapshots")}
						value={
							!project.snapshots
								? t("envNow.off")
								: snaps.data
									? t("envNow.copies", { count: ready.length })
									: snaps.error
										? "—"
										: undefined
						}
					>
						{ready.length > 0
							? formatBytes(size)
							: project.snapshots &&
								snaps.data &&
								t(building ? "envNow.row.building" : "envNow.notYet")}
					</Cell>
					<Cell
						testId="env-pool"
						label={t("envNow.pool")}
						tip={
							project.warmOrbs > 0 && idle.length + warming === 0
								? t("envNow.poolWhy")
								: undefined
						}
						value={
							orbList.data || pool.length > 0
								? t("envNow.machines", { count: idle.length })
								: orbList.error
									? "—"
									: undefined
						}
					>
						{warming > 0
							? t("envNow.warming", { count: warming })
							: idle.length > 0
								? [...new Set(idle.map((o) => o.type))].join(t("envNow.comma"))
								: t(project.warmOrbs > 0 ? "envNow.notFilled" : "envNow.notOn")}
					</Cell>
				</div>
				{run && !run.ok && run.error && (
					<p
						data-testid="env-setup-error"
						className="break-words border-border border-b py-2 text-err text-xs"
					>
						{run.error}
					</p>
				)}
				<ErrorText error={clear.error} />
				<LoadError query={orbList} />
				<LoadError query={snaps} />
				{rows.length > 0 && (
					<ul data-testid="env-rows">
						{rows.map((r) => (
							<SnapshotRow
								key={r.key}
								row={r}
								used={project.snapshots}
								provider={manyProviders}
							/>
						))}
					</ul>
				)}
				{retired.length > 0 && <Retired list={retired} />}
			</div>
		</Card>
	);
}
