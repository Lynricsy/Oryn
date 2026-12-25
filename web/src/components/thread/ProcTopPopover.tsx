/**
 * 进程占用排行（T50）：点 CPU / 内存读数打开，按对应指标降序。只显示可执行文件名，接口不提供命令行参数。
 * 只在弹层打开且页面可见时采样；停止沿用服务与终端的既有动作，不能结束任意进程。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useServiceAction } from "../../api/queries";
import { formatBytes, formatPercent } from "../../lib/format";
import { host } from "../../lib/host";
import {
	getOrbProcTop,
	type OrbProcessOwner,
	type OrbProcTop,
} from "../../lib/proc-api";
import { parseTitleCard } from "../../lib/title";
import { realtime } from "../../realtime/socket";
import { useIndex } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { Popover } from "../ui/PickerPopover";
import { ErrorText, IconButton } from "../ui/primitives";
import { EmptyLine, Skeleton } from "../ui/QueryState";
import { ConfirmStrip } from "./reports/parts";

export type ProcSort = "cpu" | "rss";

/** 两次采样开始的间隔；上一次没结束时顺延，不叠加。 */
export const PROC_POLL_MS = 2_000;

/** 挂载期间轮询排行；页面转入后台时中止在途请求，回到前台立即续上。 */
function useProcTop(orbId: string, sort: ProcSort) {
	const [data, setData] = useState<OrbProcTop | null>(null);
	const [error, setError] = useState<unknown>(null);
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		let request: AbortController | null = null;
		const sample = async () => {
			const controller = new AbortController();
			request = controller;
			const started = Date.now();
			try {
				const next = await getOrbProcTop(orbId, { sort }, controller.signal);
				if (controller.signal.aborted) return;
				setData(next);
				setError(null);
			} catch (e) {
				if (controller.signal.aborted) return;
				setError(e);
			}
			request = null;
			timer = setTimeout(
				sample,
				Math.max(0, PROC_POLL_MS - (Date.now() - started)),
			);
		};
		const stop = () => {
			clearTimeout(timer);
			timer = undefined;
			request?.abort();
			request = null;
		};
		const sync = () => {
			if (!host.isForeground()) stop();
			else if (!request && timer === undefined) void sample();
		};
		const off = host.onForegroundChange(sync);
		sync();
		return () => {
			off();
			stop();
		};
	}, [orbId, sort]);
	return { data, error };
}

type StopTarget =
	| { kind: "service"; name: string }
	| { kind: "background"; name: string; threadId: string; terminalId: string };

/** `name` 是进程名：后台任务没有自己的名字，确认时用它指明停的是哪一个。 */
function stopTargetOf(o: OrbProcessOwner, name: string): StopTarget | null {
	if (o.kind === "service" && o.serviceName)
		return { kind: "service", name: o.serviceName };
	if (o.kind === "background" && o.threadId && o.terminalId)
		return {
			kind: "background",
			name,
			threadId: o.threadId,
			terminalId: o.terminalId,
		};
	return null;
}

function OwnerText({
	owner,
	threadId,
}: {
	owner: OrbProcessOwner;
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	// 共用同一 orb 的其他线程：带上标题，免得误以为是当前线程的任务
	const other = owner.threadId && owner.threadId !== threadId;
	const title = useIndex((s) =>
		other ? s.threads[owner.threadId ?? ""]?.title : undefined,
	);
	const label =
		owner.kind === "service" && owner.serviceName
			? t("procTop.service", { name: owner.serviceName })
			: t(`procTop.owner.${owner.kind}`);
	return (
		<>
			{label}
			{other &&
				` · ${parseTitleCard(title ?? "").text || t("procTop.otherThread")}`}
		</>
	);
}

export function ProcTopPopover({
	orbId,
	threadId,
	sort,
	align,
	onClose,
}: {
	orbId: string;
	threadId: string;
	sort: ProcSort;
	align: "start" | "end";
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { data, error } = useProcTop(orbId, sort);
	const service = useServiceAction(orbId);
	/** 选中待确认的停止目标，连同选它时的 orb：不是当前 orb 上选的不确认、不发请求。 */
	const [picked, setPicked] = useState<{
		orbId: string;
		stop: StopTarget;
	} | null>(null);
	const target = picked?.orbId === orbId ? picked.stop : null;
	const [busy, setBusy] = useState(false);
	const [stopError, setStopError] = useState<unknown>(null);

	const stop = async (x: StopTarget) => {
		setBusy(true);
		setStopError(null);
		try {
			if (x.kind === "service")
				await service.mutateAsync({ name: x.name, action: "stop" });
			else
				await realtime.cmd(x.threadId, {
					type: "terminal_close",
					terminalId: x.terminalId,
				});
			setPicked(null);
		} catch (e) {
			setStopError(e);
		} finally {
			setBusy(false);
		}
	};
	const stopLabel = (x: StopTarget) =>
		x.kind === "service"
			? t("services.stop", { name: x.name })
			: t("procTop.stopTask");

	const metrics = (cpuPct: number, rssBytes: number) => {
		const cpu = formatPercent(cpuPct);
		const rss = formatBytes(rssBytes);
		return (
			<>
				<span
					className={`w-12 shrink-0 text-right ${sort === "cpu" ? "text-fg" : "text-faint"}`}
				>
					{cpu}
				</span>
				<span
					className={`w-16 shrink-0 text-right ${sort === "rss" ? "text-fg" : "text-faint"}`}
				>
					{rss}
				</span>
			</>
		);
	};

	return (
		<Popover
			onClose={onClose}
			side="bottom"
			align={align}
			className="w-96"
			maxHeight={440}
			bodyTestId="proc-top"
		>
			<section
				aria-label={t(`procTop.title.${sort}`)}
				className="flex flex-col gap-1 p-2"
			>
				<header className="flex items-center gap-2 px-1 text-xs">
					<h3 className="min-w-0 flex-1 truncate font-semibold text-fg text-sm">
						{t(`procTop.title.${sort}`)}
					</h3>
					<span className="w-12 shrink-0 text-right text-faint">CPU</span>
					<span className="w-16 shrink-0 text-right text-faint">
						{t("panel.memory")}
					</span>
					<span aria-hidden className="w-6 shrink-0" />
				</header>
				{target && (
					<ConfirmStrip
						label={stopLabel(target)}
						body={
							target.kind === "service"
								? t("procTop.confirmService", { name: target.name })
								: t("procTop.confirmTask", { name: target.name })
						}
						cancelLabel={t("common.cancel")}
						confirmLabel={t("procTop.stop")}
						danger
						busy={busy}
						onCancel={() => {
							setPicked(null);
							setStopError(null);
						}}
						onConfirm={() => void stop(target)}
					/>
				)}
				<ErrorText error={stopError} />
				{!data && !error && <Skeleton variant="text" count={6} />}
				<ErrorText error={error} />
				{data && (
					<ul className="flex flex-col">
						{data.processes.map((p) => {
							const name = p.name || t("procTop.unnamed");
							const stoppable = stopTargetOf(p.owner, name);
							const jobs =
								!stoppable &&
								p.owner.kind === "background" &&
								p.owner.threadId === threadId;
							return (
								<li
									key={p.pid}
									data-pid={p.pid}
									className="flex min-h-10 items-center gap-2 px-1 py-1 text-xs tabular-nums"
								>
									<span className="min-w-0 flex-1">
										<span className="flex min-w-0 items-baseline gap-1.5">
											<span className="min-w-0 truncate font-medium font-mono text-fg">
												{name}
											</span>
											<span className="shrink-0 text-2xs text-faint">
												PID {p.pid}
											</span>
										</span>
										<span className="block truncate text-muted">
											<OwnerText owner={p.owner} threadId={threadId} />
										</span>
									</span>
									{metrics(p.cpuPct, p.rssBytes)}
									<span className="flex w-6 shrink-0 justify-end">
										{stoppable && (
											<IconButton
												icon="stop"
												box="xs"
												label={stopLabel(stoppable)}
												pending={busy}
												onClick={() => {
													setStopError(null);
													setPicked({ orbId, stop: stoppable });
												}}
											/>
										)}
										{/* 这类子进程对不上具体任务：带去任务列表，在那里停止 */}
										{jobs && (
											<IconButton
												icon="list"
												box="xs"
												label={t("procTop.viewTasks")}
												onClick={() => {
													onClose();
													uiStore
														.getState()
														.open({ kind: "report", report: "get_jobs" });
												}}
											/>
										)}
									</span>
								</li>
							);
						})}
					</ul>
				)}
				{data?.processes.length === 0 && (
					<div className="px-1">
						<EmptyLine>{t("procTop.empty")}</EmptyLine>
					</div>
				)}
				<p className="px-1 text-2xs text-faint">{t("procTop.hint")}</p>
			</section>
		</Popover>
	);
}
