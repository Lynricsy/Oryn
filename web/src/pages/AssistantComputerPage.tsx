/**
 * Bot 的电脑（M19 步骤 4.4；M44 起按 Bot）：主 Bot 是 `/assistant/computer`，专职 Bot 是 `/assistant/b/<botId>/computer`。
 * 状态与动作都走 `bots/{id}/computer*`。绑定 `shared` 是所有用共享电脑的 Bot 共用的那台，`own` 是这个 Bot 自己的一台，
 * `none` 时整页只有「这个 Bot 不用电脑」与指向 Bot 设置的入口。
 *
 * 还没有电脑时：说明 + 「启动」（`POST …/wake`，共享电脑没有则创建并等到就绪）；独立电脑不在了时不能启动，只指向设置。
 * 有电脑时，页头一行装下全部控制：标题旁的状态（珠 + 文字）、居中的页签、右侧的电源钮（就绪时「暂停」，
 * 冻结 / 停机 / 失败时「唤醒」）与更多菜单（复制 orb ID、重置；重置先弹确认）；compact 下页签另起一行。
 * 页签内容铺满页头以下的全部空间，所选页签记在 localStorage：
 * 「概览」= orb 徽记与规格、CPU / 内存曲线（`orbs/{id}/metrics`）、最近 24 小时的状态时间线（`orbs/{id}/timeline`）
 *   与详情（绑定、工具是否就绪、最近使用、镜像、版本）；
 * 「桌面」= 与线程右面板同一个桌面内核 `OrbDesktop`，遮罩上的「唤醒」同样走 `POST …/wake`
 *   （经同一个 mutation，状态随之刷新）。M45：默认显示这个 Bot 自己的屏（`AssistantComputer.screen`）；
 *   共享电脑且 orb 上报了 `screens` 时页签顶部是屏幕切换器（`ScreenSwitcher`），所选的屏记在 URL 的 `?screen=`
 *   （链接可分享；不在列表里的值忽略，退回这个 Bot 的屏）；
 * 「文件」= `FileBrowser` + `orbFileSource(orbId)`（电脑不属于任何线程，请求不带 `thread`；没在运行时不浏览，免得把它唤醒）。
 * 状态取 `GET bots/{id}/computer`；orb 本体（桌面、实时状态）取 REST 列表叠加 WS 推送的实时 orb。
 * M47 演示模式：页头的「录一段演示」（{@link DemoControl}，确认后代主人接管这个 Bot 自己的屏并开始录制，切到桌面页签），
 * 录制中红点 + 计时 +「停止」；停下后页头下的结果条（{@link DemoResultBar}）给「让 X 学成技能」与「丢弃」。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import {
	type BotComputer,
	bindingChoice,
	useBotComputer,
	useBotComputerAction,
} from "../api/bot-queries";
import type { Orb, OrbState } from "../api/client";
import { useLiveOrbs, useOrbMetrics, useOrbs } from "../api/queries";
import { useOrbTimeline } from "../api/stats-queries";
import { useBotName } from "../components/assistant/bot-name";
import { TimelineStrip } from "../components/charts/TimelineStrip";
import {
	DemoControl,
	DemoResultBar,
	useDemoRecorder,
} from "../components/desktop/DemoRecorder";
import { OrbDesktop } from "../components/desktop/DesktopPanel";
import { ScreenSwitcher } from "../components/desktop/ScreenSwitcher";
import { FileBrowser } from "../components/files/FileBrowser";
import { PageHeader, useNativePage } from "../components/layout/PageHeader";
import {
	InfoBlock,
	InfoTag,
	OrbMetricTiles,
	Spec,
} from "../components/thread/info-parts";
import { KeyValue, Sheet } from "../components/ui/data";
import { Icon, type IconName } from "../components/ui/icons";
import { DockerBadge } from "../components/ui/OrbBadges";
import { OrbBead } from "../components/ui/OrbBead";
import { OrbEmblem } from "../components/ui/OrbEmblem";
import {
	Button,
	Dialog,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
	tabClass,
} from "../components/ui/primitives";
import { LoadError, QueryState, Skeleton } from "../components/ui/QueryState";
import { botPath, botSettingsPath, PRIMARY_BOT_ID } from "../lib/bots";
import { copyToClipboard } from "../lib/clipboard";
import { MAIN_SCREEN, type OrbScreen } from "../lib/desktop-screens";
import { orbFileSource } from "../lib/file-source";
import {
	cpuShare,
	formatDateTime,
	formatOrbCpus,
	formatOrbMemory,
	formatRelative,
	formatUptime,
} from "../lib/format";
import { focusKeys } from "../lib/roving";
import { useBreakpoint } from "../lib/viewport";
import { showToast } from "../state/toasts";

type Tab = "overview" | "desktop" | "files";
const TABS: readonly Tab[] = ["overview", "desktop", "files"];
const TAB_ICON: Record<Tab, IconName> = {
	overview: "info",
	desktop: "monitor",
	files: "folder",
};

/** localStorage 键：上次停留的页签。 */
const TAB_KEY = "oryn.assistantComputer.tab";

function readTab(): Tab {
	try {
		const v = globalThis.localStorage?.getItem(TAB_KEY);
		return TABS.find((k) => k === v) ?? "overview";
	} catch {
		return "overview";
	}
}

function saveTab(tab: Tab) {
	try {
		globalThis.localStorage?.setItem(TAB_KEY, tab);
	} catch {
		// 隐私模式下 localStorage 不可用：只在本次会话生效
	}
}

const DAY = 24 * 3600_000;

/**
 * 切换器列出的屏：orb 上报的 `screens`，这个 Bot 的屏还没上报过（第一次用）时补在末尾、按已休眠显示，
 * 切到它时连接会把它建出来。
 */
function withOwnScreen(
	screens: readonly OrbScreen[],
	own: string,
): readonly OrbScreen[] {
	if (screens.some((s) => s.id === own)) return screens;
	return [...screens, { id: own, state: "parked" }];
}

function ResetDialog({
	own,
	busy,
	onClose,
	onConfirm,
}: {
	/** 独立电脑：重置后马上新建一台；共享电脑：下次用到时重建，用共享电脑的 Bot 都受影响 */
	own: boolean;
	busy: boolean;
	onClose: () => void;
	onConfirm: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Dialog
			open
			title={t("assistantComputer.resetTitle")}
			onClose={busy ? () => {} : onClose}
			footer={
				<>
					<Button onClick={onClose} disabled={busy}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="danger"
						icon="trash"
						pending={busy}
						data-testid="computer-reset-confirm"
						onClick={onConfirm}
					>
						{t("assistantComputer.reset")}
					</Button>
				</>
			}
		>
			<p className="text-muted text-sm">
				{own
					? t("assistantComputer.resetBodyOwn")
					: t("assistantComputer.resetBody")}
			</p>
		</Dialog>
	);
}

/** 分段页签（`bg-inset` 槽 + `bg-panel` 滑块，同 `tabClass` 的约定）。 */
function ComputerTabs({
	tab,
	onSelect,
	className = "",
}: {
	tab: Tab;
	onSelect: (tab: Tab) => void;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			role="tablist"
			onKeyDown={focusKeys}
			aria-label={t("assistantComputer.title")}
			className={`flex shrink-0 gap-0.5 rounded-full bg-inset p-0.5 ${className}`}
		>
			{TABS.map((k) => (
				<button
					key={k}
					type="button"
					role="tab"
					aria-selected={tab === k}
					data-tab={k}
					onClick={() => onSelect(k)}
					className={`${tabClass(tab === k)} flex-1 justify-center ${tab === k ? "bg-panel shadow-xs" : ""}`}
				>
					<Icon name={TAB_ICON[k]} size={13} aria-hidden />
					{t(`assistantComputer.tabs.${k}`)}
				</button>
			))}
		</div>
	);
}

function FilesTab({
	orbId,
	state,
	canWake,
	onWake,
	waking,
}: {
	orbId: string;
	state: OrbState | undefined;
	canWake: boolean;
	onWake: () => void;
	waking: boolean;
}): ReactNode {
	const { t } = useTranslation();
	// 来源只随电脑变：FileBrowser 按来源数组引用决定是否重取根并清空目录树与预览，
	// 页面随任何 orb 推送重渲染，每次新建数组会把它们全部重置
	const sources = useMemo(() => [orbFileSource(orbId)], [orbId]);
	if (state !== "ready")
		return (
			<EmptyState icon="folder" title={t("assistantComputer.filesAsleep")}>
				{canWake ? (
					<Button variant="accent" icon="play" busy={waking} onClick={onWake}>
						{t("assistantComputer.wake")}
					</Button>
				) : (
					<Spinner />
				)}
			</EmptyState>
		);
	return (
		<FileBrowser sources={sources} storageKey="oryn.assistantComputer.files" />
	);
}

/** 时间戳的相对写法，悬停给出绝对时间；没有时写「从未」。 */
function When({ ts }: { ts: number | undefined }): ReactNode {
	const { t } = useTranslation();
	if (!ts)
		return <span className="text-faint">{t("assistantComputer.never")}</span>;
	return <span title={formatDateTime(ts)}>{formatRelative(ts)}</span>;
}

function ComputerOverview({
	orbId,
	computer,
	orb,
	state,
}: {
	orbId: string;
	computer: BotComputer;
	orb: Orb | undefined;
	state: OrbState | undefined;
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
	const stateLabel = state ? t(`orbState.${state}`) : "—";
	const changedAt = orb?.stateChangedAt;
	const subtitle =
		state === "ready" && changedAt
			? t("panel.uptime", {
					d: formatUptime(Date.now() - changedAt, i18n.language),
				})
			: changedAt
				? t("assistantComputer.since", { when: formatRelative(changedAt) })
				: undefined;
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
						value: t(`botComputer.choice.${bindingChoice(computer.binding)}`),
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
			data-testid="computer-overview"
			className="min-h-0 flex-1 overflow-y-auto px-3 py-4 pb-safe sm:px-6 sm:py-6"
		>
			<div className="mx-auto grid w-full max-w-5xl items-start gap-3 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
				<div className="flex min-w-0 flex-col gap-3">
					<InfoBlock className="pb-4">
						<div className="flex items-center gap-3">
							<OrbEmblem
								state={state ?? "requested"}
								cpu={samples.map(cpuShare)}
								fault={state === "failed"}
								className="-my-0.5 -ml-0.5"
							/>
							<div className="min-w-0 flex-1">
								<div className="truncate font-semibold text-2xl leading-[30px] tracking-tight">
									{stateLabel}
								</div>
								{subtitle && (
									<div className="truncate text-faint text-sm leading-[18px]">
										{subtitle}
									</div>
								)}
							</div>
						</div>
						{state === "failed" && orb?.failureReason && (
							<p className="mt-3 text-err text-xs">{orb.failureReason}</p>
						)}
						<div className="mt-3.5 flex flex-wrap items-center gap-x-3.5 gap-y-1 text-muted text-xs leading-[18px]">
							{computer.providerName && (
								<Spec icon="hardDrives" className="font-medium text-fg">
									{computer.providerName}
								</Spec>
							)}
							{computer.type && <Spec icon="box">{computer.type}</Spec>}
							{orb && (
								<>
									<Spec icon="cpu">{formatOrbCpus(orb.cpus)}</Spec>
									<Spec icon="memory">{formatOrbMemory(orb.memoryMB)}</Spec>
									{orb.nestedDocker && <DockerBadge />}
								</>
							)}
						</div>
					</InfoBlock>
					<LoadError query={metrics} />
					{state !== "deleted" && !(metrics.error && !metrics.data) && (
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
					{!computer.toolsReady && (
						<p className="mt-3 text-faint text-xs">
							{t("assistantComputer.toolsPending")}
						</p>
					)}
				</InfoBlock>
			</div>
		</div>
	);
}

/** 链到 Bot 设置里的电脑卡（改绑定）。 */
function SettingsLink({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<Link
			to={botSettingsPath(botId)}
			className="mt-3 inline-flex items-center gap-1 text-accent-ink text-sm hover:underline"
		>
			<Icon name="settings" size={14} aria-hidden />
			{t("assistantComputer.openSettings")}
		</Link>
	);
}

/** 路由：`assistant/computer`（主 Bot）与 `assistant/b/:botId/computer`。 */
export function AssistantComputerPage(): ReactNode {
	const { botId = PRIMARY_BOT_ID } = useParams();
	return <BotComputerPage key={botId} botId={botId} />;
}

function BotComputerPage({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const name = useBotName(botId);
	const status = useBotComputer(botId);
	const action = useBotComputerAction(botId);
	const nativePage = useNativePage();
	const navigate = useNavigate();
	const orbs = useLiveOrbs();
	const orbList = useOrbs();
	const [tab, setTab] = useState<Tab>(readTab);
	const [params, setParams] = useSearchParams();
	const [confirmReset, setConfirmReset] = useState(false);
	const computer = status.data;
	const orbId = computer?.orbId;
	const orb: Orb | undefined = orbId
		? orbs.find((o) => o.id === orbId)
		: undefined;
	// 屏幕（M45）：这个 Bot 自己的屏；共享电脑上有多屏时可以切到别的屏
	const ownScreen = computer?.screen ?? MAIN_SCREEN;
	const screens =
		computer?.shared && orb?.screens?.length
			? withOwnScreen(orb.screens, ownScreen)
			: undefined;
	const asked = params.get("screen");
	const screen =
		asked && screens?.some((s) => s.id === asked) ? asked : ownScreen;
	const selectScreen = (id: string) =>
		setParams(
			(prev) => {
				const next = new URLSearchParams(prev);
				if (id === ownScreen) next.delete("screen");
				else next.set("screen", id);
				return next;
			},
			{ replace: true },
		);
	const binding = computer?.binding
		? bindingChoice(computer.binding)
		: "shared";
	// 实时 orb 的状态更新（WS 推送）先于状态接口的轮询
	const state = orb?.state ?? computer?.state;
	const pending = action.isPending ? action.variables : undefined;
	// 可以唤醒：冻结、停机、失败；就绪时才能暂停
	const canWake =
		state === "frozen" || state === "stopped" || state === "failed";
	const selectTab = (k: Tab) => {
		setTab(k);
		saveTab(k);
	};
	const tabs = orbId ? (
		<ComputerTabs
			tab={tab}
			onSelect={selectTab}
			className={bp === "compact" ? "w-full" : ""}
		/>
	) : null;
	// 演示模式（M47）：录的是这个 Bot 自己的屏；开始后切到桌面页签与这块屏
	const demo = useDemoRecorder({
		botId,
		botName: name,
		orb,
		screen: ownScreen,
		onStarted: () => {
			selectTab("desktop");
			selectScreen(ownScreen);
		},
	});

	let body: ReactNode;
	if (!computer)
		body = (
			<div className="px-3 py-4 sm:px-6 sm:py-6">
				{status.error ? (
					<LoadError query={status} />
				) : (
					<div className="mx-auto grid w-full max-w-5xl items-start gap-3 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
						<div className="flex min-w-0 flex-col gap-3">
							<Skeleton variant="block" height={120} />
							<Skeleton variant="block" height={150} />
						</div>
						<Skeleton variant="block" height={280} />
					</div>
				)}
			</div>
		);
	else if (binding === "none")
		body = (
			<div
				data-testid="computer-unused"
				className="min-h-0 flex-1 overflow-y-auto px-3 pt-[12vh] pb-safe"
			>
				<EmptyState icon="laptop" title={t("assistantComputer.unusedTitle")}>
					<p className="max-w-md">{t("assistantComputer.unusedHint")}</p>
					<SettingsLink botId={botId} />
				</EmptyState>
			</div>
		);
	else if (!orbId && binding === "own")
		body = (
			<div
				data-testid="computer-gone"
				className="min-h-0 flex-1 overflow-y-auto px-3 pt-[12vh] pb-safe"
			>
				<EmptyState icon="laptop" title={t("assistantComputer.goneTitle")}>
					<p className="max-w-md">{t("assistantComputer.goneHint")}</p>
					<SettingsLink botId={botId} />
				</EmptyState>
			</div>
		);
	else if (!orbId)
		body = (
			<div
				data-testid="computer-empty"
				className="min-h-0 flex-1 overflow-y-auto px-3 pt-[12vh] pb-safe"
			>
				<EmptyState icon="laptop" title={t("assistantComputer.noneTitle")}>
					<p className="max-w-md">
						{botId === PRIMARY_BOT_ID
							? t("assistantComputer.noneHint")
							: t("assistantComputer.noneHintShared")}
					</p>
					<Button
						variant="accent"
						icon="play"
						className="mt-3"
						busy={pending !== undefined}
						onClick={() => action.mutate("wake")}
					>
						{pending === "wake"
							? t("assistantComputer.starting")
							: t("assistantComputer.start")}
					</Button>
					<ErrorText error={action.error} />
				</EmptyState>
			</div>
		);
	else if (tab === "overview")
		body = (
			<ComputerOverview
				orbId={orbId}
				computer={computer}
				orb={orb}
				state={state}
			/>
		);
	else
		body = (
			<div role="tabpanel" className="flex min-h-0 flex-1 flex-col">
				{tab === "files" ? (
					<FilesTab
						orbId={orbId}
						state={state}
						canWake={canWake}
						waking={pending !== undefined}
						onWake={() => action.mutate("wake")}
					/>
				) : orb ? (
					<>
						{screens && (
							<ScreenSwitcher
								orb={orb}
								screens={screens}
								value={screen}
								own={ownScreen}
								onChange={selectScreen}
							/>
						)}
						<div className="min-h-0 flex-1">
							<OrbDesktop
								orb={orb}
								screen={screen}
								onWake={() => action.mutateAsync("wake")}
							/>
						</div>
					</>
				) : orbList.error ? (
					<div className="px-3 pt-4 sm:px-6 sm:pt-6">
						<LoadError query={orbList} />
					</div>
				) : (
					<div className="flex flex-1 items-center justify-center">
						<Spinner />
					</div>
				)}
			</div>
		);

	const title =
		botId === PRIMARY_BOT_ID
			? t("assistantComputer.title")
			: t("assistantComputer.botTitle", { name });
	const stateText = state ? t(`orbState.${state}`) : "—";
	const powerItem: MenuItem =
		state === "ready"
			? {
					key: "pause",
					icon: "pause",
					label: t("assistantComputer.pause"),
					disabled: pending !== undefined,
					onSelect: () => action.mutate("pause"),
				}
			: {
					key: "wake",
					icon: "play",
					label: t("assistantComputer.wake"),
					disabled: pending !== undefined || !canWake,
					onSelect: () => action.mutate("wake"),
				};
	const menuItems: MenuItem[] = orbId
		? [
				{
					key: "copy",
					icon: "copy",
					label: t("assistantComputer.copyId"),
					native: { copy: orbId },
					onSelect: async () => {
						const ok = await copyToClipboard(orbId);
						showToast(
							ok
								? { text: t("common.copied") }
								: { text: t("contextMenu.copyFailed"), tone: "err" },
						);
					},
				},
				{
					key: "reset",
					icon: "refresh",
					danger: true,
					disabled: pending !== undefined,
					label: t("assistantComputer.reset"),
					onSelect: () => setConfirmReset(true),
				},
			]
		: [];

	return (
		<Sheet inset={bp === "expanded"} className="flex h-full min-h-0 flex-col">
			<PageHeader
				icon="laptop"
				title={title}
				flow
				heading={
					<>
						<Icon name="laptop" size={16} className="shrink-0 text-faint" />
						<h1 className="min-w-0 shrink truncate font-semibold text-sm">
							{title}
						</h1>
						{orbId && (
							<span
								data-testid="computer-state"
								className="inline-flex shrink-0 items-center gap-1.5 text-muted text-xs"
							>
								{state && <OrbBead state={state} size={10} />}
								{stateText}
								{pending && <Spinner size={11} />}
							</span>
						)}
						<div className="min-w-0 flex-1" />
						{bp !== "compact" && tabs}
					</>
				}
				actions={
					orbId && (
						<div
							data-testid="computer-status"
							className="flex shrink-0 items-center gap-1"
						>
							<DemoControl rec={demo} compact={bp === "compact"} />
							{state === "ready" ? (
								<Button
									size="sm"
									icon="pause"
									pending={pending !== undefined}
									onClick={() => action.mutate("pause")}
								>
									{t("assistantComputer.pause")}
								</Button>
							) : (
								<Button
									size="sm"
									variant="accent"
									icon="play"
									pending={pending !== undefined}
									disabled={!canWake}
									onClick={() => action.mutate("wake")}
								>
									{t("assistantComputer.wake")}
								</Button>
							)}
							<Menu
								items={menuItems}
								trigger={(p) => (
									<IconButton
										{...p}
										icon="more"
										label={t("assistantComputer.more")}
									/>
								)}
							/>
						</div>
					)
				}
				nav={{
					id: `computer:${botId}`,
					meta: orbId ? [{ text: stateText }] : [],
					menu: orbId
						? [[powerItem], menuItems]
						: [
								[
									{
										key: "bot",
										icon: "message",
										label: t("botBranch.backToMain", { name }),
										onSelect: () => navigate(botPath(botId)),
									},
								],
							],
				}}
			/>
			{bp === "compact" && tabs && (
				<div className="flex shrink-0 items-center gap-2 border-border border-b px-3 py-1.5">
					<div className="min-w-0 flex-1">{tabs}</div>
					{/* 悬浮页头里放不下录制控件：和页签排在一行 */}
					{nativePage && <DemoControl rec={demo} compact />}
				</div>
			)}
			{computer && status.error ? (
				<div className="shrink-0 border-border border-b px-4 py-2">
					<LoadError query={status} />
				</div>
			) : null}
			{orbId && action.error ? (
				<div className="shrink-0 border-border border-b px-4 py-2">
					<ErrorText error={action.error} />
				</div>
			) : null}
			{orbId && <DemoResultBar rec={demo} botName={name} />}
			<div className="flex min-h-0 flex-1 flex-col">{body}</div>
			{confirmReset && (
				<ResetDialog
					own={binding === "own"}
					busy={pending === "reset"}
					onClose={() => setConfirmReset(false)}
					onConfirm={() =>
						action.mutate("reset", {
							onSettled: () => setConfirmReset(false),
						})
					}
				/>
			)}
		</Sheet>
	);
}
