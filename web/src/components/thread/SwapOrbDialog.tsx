/**
 * 更换 orb 规格（M37 热换）：当前规格、同 provider 的可选类型（核数 / 内存；磁盘随快照原样带过去，不展示）、
 * 一起搬的线程（`Orb.threadIds`，含已归档的）与影响清单。提交后关闭，进度在信息面板的 orb 块里显示。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Orb } from "../../api/client";
import {
	useArchivedThreads,
	useProviders,
	useSwapOrb,
} from "../../api/queries";
import { formatOrbCpus, formatOrbMemory } from "../../lib/format";
import { swapBlock } from "../../lib/orb-swap";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { Badge, Callout } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { DockerBadge, typeHasDocker } from "../ui/OrbBadges";
import { Button, Dialog, ErrorText, Radio, Spinner } from "../ui/primitives";
import { useOrbOf } from "./ThreadHeader";

const IMPACT = [
	{ key: "turn", icon: "clock" },
	{ key: "services", icon: "restart" },
	{ key: "browser", icon: "globe" },
	{ key: "rollback", icon: "undo" },
] as const satisfies readonly { key: string; icon: IconName }[];

function Section({ title, children }: { title: string; children: ReactNode }) {
	return (
		<section className="mt-4 first:mt-0">
			<h3 className="mb-1.5 font-medium text-muted text-xs">{title}</h3>
			{children}
		</section>
	);
}

/** 一起搬的线程：标题取线程索引，索引里没有的（已归档）再到归档列表里找。 */
function SwapThreads({ orb, threadId }: { orb: Orb; threadId: string }) {
	const { t } = useTranslation();
	const live = useIndex((s) => s.threads);
	const missing = orb.threadIds.some((id) => !live[id]);
	const archived = useArchivedThreads(missing);
	const rows = orb.threadIds.map((id) => {
		const th = live[id] ?? archived.data?.threads.find((x) => x.id === id);
		return {
			id,
			title: th?.title ? parseTitleCard(th.title).text : t("orbSwap.untitled"),
			archived: Boolean(th?.archivedAt),
		};
	});
	return (
		<Section title={`${t("orbSwap.threads")} · ${rows.length}`}>
			<p className="mb-1.5 text-faint text-xs">{t("orbSwap.threadsHint")}</p>
			<ul
				data-testid="swap-threads"
				className="flex max-h-40 flex-col gap-0.5 overflow-y-auto rounded-lg border border-border bg-panel/60 p-1"
			>
				{rows.map((r) => (
					<li
						key={r.id}
						data-thread-id={r.id}
						className="flex min-w-0 items-center gap-2 rounded-md px-2 py-1 text-sm"
					>
						<Icon
							name={r.archived ? "archive" : "message"}
							size={13}
							aria-hidden
							className="shrink-0 text-faint"
						/>
						<span className="min-w-0 flex-1 truncate" title={r.title}>
							{r.title}
						</span>
						{r.id === threadId && <Badge>{t("orbSwap.thisThread")}</Badge>}
						{r.archived && <Badge tone="warn">{t("orbSwap.archived")}</Badge>}
					</li>
				))}
			</ul>
		</Section>
	);
}

export function SwapOrbDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const providers = useProviders();
	const swap = useSwapOrb();
	const [type, setType] = useState<string | null>(null);
	const blocked = swapBlock(orb);
	const provider = providers.data?.providers.find(
		(p) => p.id === orb?.providerId,
	);
	const types = provider?.orbTypes ?? [];
	const submit = () => {
		if (!orb || !type) return;
		swap.mutate({ orb, type }, { onSuccess: onClose });
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("orbSwap.title")}
			bodyTestId="swap-orb-body"
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						disabled={!type || blocked !== null || swap.isPending}
						onClick={submit}
					>
						{swap.isPending ? <Spinner /> : t("orbSwap.submit")}
					</Button>
				</>
			}
		>
			<p className="mb-4 text-muted text-sm">{t("orbSwap.intro")}</p>
			{blocked && (
				<div className="mb-4">
					<Callout tone="warn" icon="alert">
						{t(`orbSwap.blocked.${blocked}`)}
					</Callout>
				</div>
			)}
			{orb && (
				<>
					<Section title={t("orbSwap.current")}>
						<div className="flex flex-wrap items-center gap-1.5 text-sm">
							<span className="font-medium">{orb.type}</span>
							<Badge>{formatOrbCpus(orb.cpus)}</Badge>
							<Badge>{formatOrbMemory(orb.memoryMB)}</Badge>
							{orb.providerName && (
								<span className="text-faint text-xs">{orb.providerName}</span>
							)}
						</div>
					</Section>
					<Section title={t("orbSwap.target")}>
						{providers.isPending ? (
							<Spinner />
						) : types.every((ot) => ot.name === orb.type) ? (
							<p className="text-faint text-sm">{t("orbSwap.noTypes")}</p>
						) : (
							<div
								role="radiogroup"
								aria-label={t("orbSwap.target")}
								className="flex flex-col gap-1.5"
							>
								{types.map((ot) => {
									const current = ot.name === orb.type;
									return (
										// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
										<label
											key={ot.name}
											className={`flex items-center gap-3 rounded-lg border px-3 py-2 transition-colors duration-150 ${current ? "cursor-default border-border bg-inset/60 opacity-60" : type === ot.name ? "cursor-pointer border-accent bg-accent-soft" : "cursor-pointer border-border bg-panel/60 hover:bg-hover"}`}
										>
											<Radio
												name="orb-type"
												value={ot.name}
												checked={type === ot.name}
												disabled={current || blocked !== null}
												onChange={() => setType(ot.name)}
											/>
											<span className="min-w-0 flex-1 truncate font-medium text-sm">
												{ot.name}
											</span>
											<Badge>{formatOrbCpus(ot.cpus)}</Badge>
											<Badge>{formatOrbMemory(ot.memoryMB)}</Badge>
											{typeHasDocker(ot) && <DockerBadge />}
											{current && (
												<Badge tone="accent">{t("orbSwap.currentBadge")}</Badge>
											)}
										</label>
									);
								})}
							</div>
						)}
					</Section>
					<SwapThreads orb={orb} threadId={threadId} />
					<Section title={t("orbSwap.impactTitle")}>
						<ul className="flex flex-col gap-1.5">
							{IMPACT.map((it) => (
								<li
									key={it.key}
									className="flex items-start gap-2 text-muted text-xs leading-[18px]"
								>
									<Icon
										name={it.icon}
										size={13}
										aria-hidden
										className="mt-[2px] shrink-0 text-faint"
									/>
									{t(`orbSwap.impact.${it.key}`)}
								</li>
							))}
						</ul>
					</Section>
				</>
			)}
			<div className="mt-3 empty:hidden">
				<ErrorText error={swap.error} />
			</div>
		</Dialog>
	);
}
