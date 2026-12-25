/**
 * 更换 orb 规格（M37 热换；M39 跨 provider）：当前规格、可选类型（核数 / 内存；同 provider 时磁盘随快照原样带过去，不展示）、
 * 一起搬的线程（`Orb.threadIds`，含已归档的）与影响清单。类型按 provider 分组：当前 provider 在前，其它在线、未停用的
 * provider 在后；选中其它 provider 的类型时追加「会丢的东西」清单，请求体带上 `provider`。
 * 提交后关闭，进度在信息面板的 orb 块里显示。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Orb, Provider } from "../../api/client";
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
import { Button, Dialog, ErrorText, Radio } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { useOrbOf } from "./ThreadHeader";

const IMPACT = [
	{ key: "turn", icon: "clock" },
	{ key: "services", icon: "restart" },
	{ key: "browser", icon: "globe" },
	{ key: "processes", icon: "terminal" },
	{ key: "rollback", icon: "undo" },
] as const satisfies readonly { key: string; icon: IconName }[];

/** 跨 provider 热换只搬工作区归档里的内容（计划第 8 节），这些不随迁。 */
const LOST = [
	{ key: "caches", icon: "package" },
	{ key: "services", icon: "restart" },
	{ key: "browser", icon: "globe" },
] as const satisfies readonly { key: string; icon: IconName }[];

function ItemList({
	items,
	testId,
}: {
	items: readonly { key: string; icon: IconName; text: string }[];
	testId?: string;
}) {
	return (
		<ul data-testid={testId} className="flex flex-col gap-1.5">
			{items.map((it) => (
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
					{it.text}
				</li>
			))}
		</ul>
	);
}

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
			{missing && <LoadError query={archived} />}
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

interface Target {
	provider: string;
	type: string;
}

/** 一个 provider 的可选类型；`current` 为来源 orb 的类型（同 provider 时不可选）。 */
function TypeGroup({
	provider,
	current,
	target,
	disabled,
	heading,
	onPick,
}: {
	provider: Provider;
	current: string | undefined;
	target: Target | null;
	disabled: boolean;
	heading: ReactNode;
	onPick: (t: Target) => void;
}) {
	const { t } = useTranslation();
	return (
		<div data-provider={provider.name} className="flex flex-col gap-1.5">
			{heading}
			{provider.orbTypes.map((ot) => {
				const isCurrent = ot.name === current;
				const checked =
					target?.provider === provider.id && target.type === ot.name;
				return (
					// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
					<label
						key={ot.name}
						className={`flex items-center gap-3 rounded-lg border px-3 py-2 transition-colors duration-150 ${isCurrent ? "cursor-default border-border bg-inset/60 opacity-60" : checked ? "cursor-pointer border-accent bg-accent-soft" : "cursor-pointer border-border bg-panel/60 hover:bg-hover"}`}
					>
						<Radio
							name="orb-type"
							value={ot.name}
							checked={checked}
							disabled={isCurrent || disabled}
							onChange={() => onPick({ provider: provider.id, type: ot.name })}
						/>
						<span className="min-w-0 flex-1 truncate font-medium text-sm">
							{ot.name}
						</span>
						<Badge>{formatOrbCpus(ot.cpus)}</Badge>
						<Badge>{formatOrbMemory(ot.memoryMB)}</Badge>
						{typeHasDocker(ot) && <DockerBadge />}
						{isCurrent && (
							<Badge tone="accent">{t("orbSwap.currentBadge")}</Badge>
						)}
					</label>
				);
			})}
		</div>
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
	const [target, setTarget] = useState<Target | null>(null);
	const blocked = swapBlock(orb);
	const all = providers.data?.providers ?? [];
	const own = all.find((p) => p.id === orb?.providerId);
	const others = all.filter(
		(p) =>
			p.id !== orb?.providerId &&
			p.online &&
			p.disabledAt === undefined &&
			p.orbTypes.length > 0,
	);
	const ownChoices = own?.orbTypes.some((ot) => ot.name !== orb?.type) ?? false;
	const cross = target !== null && target.provider !== orb?.providerId;
	const submit = () => {
		if (!orb || !target) return;
		swap.mutate(
			cross
				? { orb, type: target.type, provider: target.provider }
				: { orb, type: target.type },
			{ onSuccess: onClose },
		);
	};
	const providerHeading = (p: Provider, other: boolean) =>
		others.length > 0 && (
			<div className="mt-1 flex items-center gap-1.5 text-faint text-xs first:mt-0">
				<Icon name="hardDrives" size={12} aria-hidden />
				<span className="font-medium">{p.name}</span>
				{other && <Badge tone="warn">{t("orbSwap.crossProvider")}</Badge>}
			</div>
		);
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
						busy={swap.isPending}
						disabled={!target || blocked !== null}
						onClick={submit}
					>
						{t("orbSwap.submit")}
					</Button>
				</>
			}
		>
			<p className="mb-4 text-muted text-sm">
				{t(cross ? "orbSwap.introCross" : "orbSwap.intro")}
			</p>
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
						<LoadError query={providers} />
						{providers.isPending ? (
							<Skeleton variant="rows" />
						) : !providers.data ? null : !ownChoices && others.length === 0 ? (
							<p className="text-faint text-sm">{t("orbSwap.noTypes")}</p>
						) : (
							<div
								role="radiogroup"
								aria-label={t("orbSwap.target")}
								className="flex flex-col gap-3"
							>
								{own && (
									<TypeGroup
										provider={own}
										current={orb.type}
										target={target}
										disabled={blocked !== null}
										heading={providerHeading(own, false)}
										onPick={setTarget}
									/>
								)}
								{others.map((p) => (
									<TypeGroup
										key={p.id}
										provider={p}
										current={undefined}
										target={target}
										disabled={blocked !== null}
										heading={providerHeading(p, true)}
										onPick={setTarget}
									/>
								))}
							</div>
						)}
					</Section>
					{cross && (
						<Section title={t("orbSwap.lostTitle")}>
							<p className="mb-1.5 text-faint text-xs">
								{t("orbSwap.lostHint")}
							</p>
							<ItemList
								testId="swap-lost"
								items={LOST.map((it) => ({
									...it,
									text: t(`orbSwap.lost.${it.key}`),
								}))}
							/>
						</Section>
					)}
					<SwapThreads orb={orb} threadId={threadId} />
					<Section title={t("orbSwap.impactTitle")}>
						<ItemList
							items={IMPACT.map((it) => ({
								...it,
								text: t(`orbSwap.impact.${it.key}`),
							}))}
						/>
					</Section>
				</>
			)}
			<div className="mt-3 empty:hidden">
				<ErrorText error={swap.error} />
			</div>
		</Dialog>
	);
}
