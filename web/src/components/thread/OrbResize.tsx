/**
 * agent 换 orb 配置的申请（`Orb.resize`）与资源压力（`Orb.pressure`）：
 * - `OrbResizeCard`：输入坞里的确认卡（待批准），批准后到生效前换成一行进度。申请挂在 orb 上，同一台 orb 的线程都能看到并处理；
 * - `ResizeNotice` / `PressureNotice`：信息面板 orb 规格下面的提示行。
 * `mode = swap` 批准后转为热换，进度由信息面板的 `SwapNotice` 显示，这里不重复。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, type Orb, type Schemas } from "../../api/client";
import {
	refreshOrb,
	useDecideOrbResize,
	useOrbMetrics,
	useProviders,
	useProvidersOverview,
	useRestoreOrbResize,
} from "../../api/queries";
import {
	cpuShare,
	formatCoresUsed,
	formatCpus,
	formatMemoryMB,
	formatOrbSpec,
	formatPercent,
} from "../../lib/format";
import { swapActive } from "../../lib/orb-swap";
import { showToast } from "../../state/toasts";
import { CardScroll } from "../ui/CardScroll";
import { Callout } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, ErrorText, Spinner } from "../ui/primitives";
import { useOrbOf } from "./ThreadHeader";
import { RequestFrame } from "./UiRequestCard";

type OrbResize = Schemas["OrbResize"];

/** 申请已被别处处理（另一台设备、同一台 orb 的另一个线程，或已自动恢复）。 */
function alreadyHandled(error: unknown): boolean {
	return (
		error instanceof ApiError &&
		(error.code === "resize_not_pending" ||
			error.code === "resize_not_applied" ||
			orbReplaced(error))
	);
}

/** 线程已经换到别的 orb：这张卡片说的是换下的那台，什么都没有调整。 */
function orbReplaced(error: unknown): boolean {
	return error instanceof ApiError && error.code === "resize_orb_replaced";
}

/** 线程所在 orb 上等主人批准的申请数（0 或 1）：并进输入坞的「另有 N 个待答」与胶囊的「N 项待你处理」。 */
export function usePendingResizeCount(threadId: string): number {
	return useOrbOf(threadId)?.resize?.state === "pending" ? 1 : 0;
}

/** `held`：输入坞里还有提问或计划待处理时先不展开，两张高卡片叠起来会超出屏幕。 */
export function OrbResizeCard({
	threadId,
	held,
}: {
	threadId: string;
	held: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const resize = orb?.resize;
	if (!orb || !resize) return null;
	if (resize.state === "pending")
		return held ? null : (
			<PendingCard key={resize.id} orb={orb} resize={resize} />
		);
	if (resize.state !== "applying" || swapActive(orb.swap)) return null;
	return (
		<div
			role="status"
			data-testid="orb-resize-applying"
			className="flex items-center gap-2.5 px-3.5 py-2.5 text-sm"
		>
			<span className="inline-flex w-4 shrink-0 justify-center text-accent">
				<Spinner size={14} />
			</span>
			<span className="min-w-0 flex-1 break-words">
				{t("orbResize.applying", { type: resize.toType })}
			</span>
		</div>
	);
}

export type ResizeDecision = "approve" | "decline";

/** 批准或不换：对话里的卡与收件箱共用。`elsewhere` = 别处先答了或环境已更换，这次没有收下；没成的原因在 `decide.error`。 */
export function useResizeDecision() {
	const { t } = useTranslation();
	const decide = useDecideOrbResize();
	const submit = async (
		orb: Orb,
		resize: OrbResize,
		decision: ResizeDecision,
	): Promise<"done" | "elsewhere" | "failed"> => {
		try {
			const res = await decide.mutateAsync({ orb, resize, decision });
			if (res.state === "failed")
				showToast({
					tone: "err",
					text: t("orbResize.applyFailed", {
						type: res.toType,
						reason: res.error || t("orbResize.noReason"),
					}),
				});
			return "done";
		} catch (e) {
			// 卡片会随刷新消失，结果用轻提示说明；其它错误留在卡片里
			if (!alreadyHandled(e)) return "failed";
			showToast({
				text: t(
					orbReplaced(e) ? "orbResize.orbReplaced" : "orbResize.alreadyHandled",
				),
			});
			void refreshOrb(orb.id).catch(() => undefined);
			return "elsewhere";
		}
	};
	return { decide, submit };
}

function PendingCard({ orb, resize }: { orb: Orb; resize: OrbResize }) {
	const { t } = useTranslation();
	const { decide, submit } = useResizeDecision();
	// 成功后等 orb 推送把卡片收走，期间也不能再点
	const busy = decide.isPending || decide.isSuccess;
	const pick = (decision: ResizeDecision) =>
		busy && decide.variables?.decision === decision && <Spinner size={12} />;
	return (
		<RequestFrame
			data-testid="orb-resize-card"
			head={t("orbResize.title", { type: resize.toType })}
			icon="box"
			actions={null}
		>
			<CardScroll className="flex flex-col gap-3">
				<Facts orb={orb} resize={resize} />
				{/* 放在理由前面：理由再长也不会把「会中断」挤到要滚动才看得见的地方 */}
				{resize.mode === "swap" ? (
					<div data-testid="orb-resize-interrupts">
						<Callout tone="warn" icon="alert">
							{t("orbResize.swapImpact")}
						</Callout>
					</div>
				) : (
					<p className="text-muted text-xs">{t("orbResize.liveImpact")}</p>
				)}
				<div>
					<div className="mb-1 text-faint text-xs">{t("orbResize.reason")}</div>
					<p
						data-testid="orb-resize-reason"
						className="whitespace-pre-wrap rounded-md bg-inset px-2.5 py-2 text-fg text-sm [overflow-wrap:anywhere]"
					>
						{resize.reason}
					</p>
				</div>
			</CardScroll>
			<div className="flex shrink-0 flex-wrap items-center justify-end gap-2 px-4 pt-1 pb-3">
				{!alreadyHandled(decide.error) && (
					<div className="min-w-0 flex-1 basis-40 empty:hidden">
						<ErrorText error={decide.error} />
					</div>
				)}
				<Button
					pending={busy}
					onClick={() => void submit(orb, resize, "decline")}
				>
					{pick("decline")}
					{t("orbResize.decline")}
				</Button>
				<Button
					variant="accent"
					pending={busy}
					onClick={() => void submit(orb, resize, "approve")}
				>
					{pick("approve")}
					{t("orbResize.approve")}
				</Button>
			</div>
		</RequestFrame>
	);
}

/** 换前换后的规格、orb 现在的占用、宿主机余量；取不到的行不显示。 */
function Facts({ orb, resize }: { orb: Orb; resize: OrbResize }) {
	const { t } = useTranslation();
	const types = useProviders().data?.providers.find(
		(p) => p.id === orb.providerId,
	)?.orbTypes;
	const sample = useOrbMetrics(
		orb.state === "ready" ? orb.id : undefined,
	).data?.samples.at(-1);
	const hostItem = useProvidersOverview().data?.providers.find(
		(p) => p.provider.id === orb.providerId,
	);
	const host = hostItem?.provider.online ? hostItem.hostMetrics : undefined;
	const typeSpec = (name: string) => {
		const type = types?.find((x) => x.name === name);
		return (
			<span className="inline-flex flex-wrap items-baseline gap-x-1.5">
				<span className="font-medium [overflow-wrap:anywhere]">{name}</span>
				{type && (
					<span className="text-muted text-xs">
						{formatOrbSpec(type.cpus, type.memoryMB)}
					</span>
				)}
			</span>
		);
	};
	const usage = (cpu: string | undefined, memory: string) =>
		[
			cpu !== undefined && t("orbResize.cpu", { value: cpu }),
			t("orbResize.memory", { value: memory }),
		]
			.filter(Boolean)
			.join(" · ");
	return (
		<dl className="grid grid-cols-[max-content_minmax(0,1fr)] items-baseline gap-x-3 gap-y-1.5 text-sm">
			<dt className="text-faint text-xs">{t("orbResize.change")}</dt>
			<dd className="m-0 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
				{typeSpec(resize.fromType)}
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="shrink-0 text-faint"
				/>
				{typeSpec(resize.toType)}
			</dd>
			{sample && (
				<>
					<dt className="text-faint text-xs">{t("orbResize.usage")}</dt>
					<dd className="m-0 min-w-0 text-xs tabular-nums">
						{usage(
							formatCoresUsed(sample) ?? formatPercent(cpuShare(sample)),
							sample.memLimitMB > 0
								? `${formatMemoryMB(sample.memUsedMB)} / ${formatMemoryMB(sample.memLimitMB)}`
								: formatMemoryMB(sample.memUsedMB),
						)}
					</dd>
				</>
			)}
			{host && (
				<>
					<dt className="text-faint text-xs">{t("orbResize.host")}</dt>
					<dd className="m-0 min-w-0 text-xs tabular-nums">
						{usage(
							host.cpuPct === undefined
								? undefined
								: t("panel.cores", {
										n: formatCpus(
											host.cpuCores * Math.max(0, 1 - host.cpuPct / 100),
										),
									}),
							formatMemoryMB(
								host.memAvailableMB ??
									Math.max(0, host.memTotalMB - host.memUsedMB),
							),
						)}
					</dd>
				</>
			)}
		</dl>
	);
}

/** 信息面板：申请待批准、正在调整，或已临时扩容（没能自动恢复时给原因）与「现在恢复」。 */
export function ResizeNotice({ orb }: { orb: Orb }): ReactNode {
	const { t } = useTranslation();
	const restore = useRestoreOrbResize();
	const resize = orb.resize;
	if (!resize) return null;
	if (resize.state === "applying" && swapActive(orb.swap)) return null;
	const submit = async () => {
		try {
			await restore.mutateAsync({ orb, resize });
		} catch (e) {
			if (!alreadyHandled(e)) return;
			showToast({
				text: t(
					orbReplaced(e)
						? "orbResize.orbReplaced"
						: "orbResize.alreadyRestored",
				),
			});
			void refreshOrb(orb.id).catch(() => undefined);
		}
	};
	const applied = resize.state === "applied";
	const applying = resize.state === "applying";
	const full =
		restore.error instanceof ApiError && restore.error.code === "resize_busy";
	return (
		<div
			data-testid="orb-resize-notice"
			data-state={resize.state}
			className="mt-2.5 flex items-start gap-2 text-sm leading-5"
		>
			{applying ? (
				<span className="mt-1 inline-flex w-3 shrink-0 justify-center text-faint">
					<Spinner size={12} />
				</span>
			) : (
				<span
					aria-hidden
					className="mx-0.5 mt-1.5 h-2 w-2 shrink-0 rounded-full bg-accent"
				/>
			)}
			<div className="min-w-0 flex-1">
				<div role="status" className="[overflow-wrap:anywhere]">
					{applied
						? t("orbResize.applied", { type: resize.fromType })
						: t(applying ? "orbResize.applying" : "orbResize.awaiting", {
								type: resize.toType,
							})}
				</div>
				{applied && (
					<p className="mt-0.5 text-muted text-xs">
						{t("orbResize.restoreHint", { type: resize.fromType })}
					</p>
				)}
				{applied && resize.error && !full && (
					<p className="mt-0.5 text-warn-ink text-xs [overflow-wrap:anywhere]">
						{t("orbResize.restoreFailed", { reason: resize.error })}
					</p>
				)}
				{applied && !alreadyHandled(restore.error) && (
					<div className="mt-1 empty:hidden">
						<ErrorText
							error={
								full
									? new Error(
											t("orbResize.restoreBusy", {
												type: resize.fromType,
												reason: (restore.error as ApiError).message,
											}),
										)
									: restore.error
							}
						/>
					</div>
				)}
			</div>
			{applied && (
				<Button
					size="sm"
					className="-my-1 shrink-0"
					busy={restore.isPending}
					onClick={() => void submit()}
				>
					{t("orbResize.restore")}
				</Button>
			)}
		</div>
	);
}

/** 终端里还有程序在跑：说明这台 orb 为什么一直不休眠。 */
export function TerminalAwakeNotice({ orb }: { orb: Orb }): ReactNode {
	const { t, i18n } = useTranslation();
	// Box 本来就不因空闲休眠
	if (orb.state !== "ready" || orb.box || !orb.terminals?.length) return null;
	return (
		<div
			role="status"
			data-testid="orb-terminal-awake"
			className="mt-2.5 flex items-start gap-1.5 text-muted text-xs leading-[18px]"
		>
			<Icon name="terminal" size={14} aria-hidden className="mt-0.5 shrink-0" />
			<div className="min-w-0 break-words">
				{t("orbAwake.terminal", {
					names: new Intl.ListFormat(i18n.language).format(orb.terminals),
				})}
			</div>
		</div>
	);
}

/** 信息面板：现在持续紧张的资源。磁盘慢换配置解决不了，单独说明。 */
export function PressureNotice({ orb }: { orb: Orb }): ReactNode {
	const { t, i18n } = useTranslation();
	const pressure = orb.pressure;
	if (!pressure?.length) return null;
	const names = new Intl.ListFormat(i18n.language).format(
		pressure.map((kind) => t(`orbResize.pressure.${kind}`)),
	);
	return (
		<div
			role="status"
			data-testid="orb-pressure"
			className="mt-2.5 flex items-start gap-1.5 text-warn-ink text-xs leading-[18px]"
		>
			<Icon name="gauge" size={14} aria-hidden className="mt-0.5 shrink-0" />
			<div className="min-w-0 flex-1">
				{t("orbResize.pressure.line", { names })}
				{pressure.includes("disk") && (
					<div className="text-muted">{t("orbResize.pressure.diskHint")}</div>
				)}
			</div>
		</div>
	);
}
