/**
 * Bot 的电脑：右侧栏里的一层，放大后铺满整页（同一棵树，桌面连接、选的屏、标签和录制都不重来）。
 * 状态与动作走 `bots/{id}/computer*`。每次打开停在「桌面」。
 *
 * - 顶栏：名字与状态、录一段演示、暂停 / 唤醒、放大 / 收回、更多（复制 orb ID、Bot 设置、重置）。
 * - 桌面：{@link OrbDesktop} 的侧栏排法，画面在上，换屏、Profile、谁在操作和任务栏在下。缺省看这个 Bot 自己的屏；
 *   停机、冻结、启动失败时画面处给「唤醒」。手机上放大是触屏全屏页（`onBack`）。
 * - 概览见 `ComputerOverview`；文件没在运行时不读，免得把它唤醒。
 * - 没有电脑、不用电脑、绑定的那台已不在时，没有标签，只有一句话和一个动作。
 * - 状态取 `GET bots/{id}/computer`，实时状态取 WS 推送的 orb；刷新失败时在标签下面写明并给重试，已读到的照常显示。
 */
import {
	type ReactNode,
	useCallback,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useAttention } from "../../api/attention-queries";
import {
	bindingChoice,
	useBotComputer,
	useBotComputerAction,
} from "../../api/bot-queries";
import type { Orb, OrbState } from "../../api/client";
import { useLiveOrbs, useOrbs } from "../../api/queries";
import { mayBeDesktopAsk } from "../../lib/attention";
import { botSettingsPath, PRIMARY_BOT_ID } from "../../lib/bots";
import { copyToClipboard } from "../../lib/clipboard";
import { confirmAction } from "../../lib/confirm";
import { deriveDesktopControl } from "../../lib/desktop-ask";
import {
	MAIN_SCREEN,
	type OrbScreen,
	screenDesktop,
} from "../../lib/desktop-screens";
import { orbFileSource } from "../../lib/file-source";
import { isPhone, turnTo } from "../../lib/landscape";
import { focusKeys } from "../../lib/roving";
import { answerUi } from "../../state/actions";
import { showToast } from "../../state/toasts";
import {
	DemoControl,
	DemoResultBar,
	useDemoRecorder,
} from "../desktop/DemoRecorder";
import { OrbDesktop } from "../desktop/DesktopPanel";
import { ScreenSwitcher } from "../desktop/ScreenSwitcher";
import { FileBrowser } from "../files/FileBrowser";
import { RailLayer } from "../rail/RailLayer";
import { useAskEndedToast } from "../thread/desk-entry";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { OrbBead } from "../ui/OrbBead";
import {
	Button,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
	tabClass,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { useBotName } from "./bot-name";
import { ComputerOverview } from "./ComputerOverview";
import type { ComputerView } from "./computer-view";

type Tab = "desktop" | "overview" | "files";
const TABS: readonly Tab[] = ["desktop", "overview", "files"];
const TAB_ICON: Record<Tab, IconName> = {
	desktop: "monitor",
	overview: "info",
	files: "folder",
};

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

export default function ComputerLayer({
	botId,
	back,
	view,
	onView,
	compact,
}: {
	botId: string;
	back: string;
	view: ComputerView;
	onView: (view: ComputerView | null) => void;
	compact: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const name = useBotName(botId);
	const status = useBotComputer(botId);
	const action = useBotComputerAction(botId);
	const orbs = useLiveOrbs();
	const orbList = useOrbs();
	const [tab, setTab] = useState<Tab>("desktop");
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
	const screen =
		view.screen && screens?.some((s) => s.id === view.screen)
			? view.screen
			: ownScreen;
	// 从「等你的」进来：停在桌面；那件事已经结束就说一声，免得对着一块没有请求的桌面。
	// 结没结束只看「等你的」清单：电脑停着、屏上的状态晚到时，请求都还在。清单进来时重新读一次，没读到不下结论
	const ended = useAskEndedToast();
	const attention = useAttention(botId, view.ask === true);
	const [listed, setListed] = useState(false);
	const still = attention.data?.waiting.some(mayBeDesktopAsk);
	const asking =
		orb?.state === "ready" &&
		deriveDesktopControl(screenDesktop(orb, ownScreen)?.control).ask !==
			undefined;
	const { refetch } = attention;
	useLayoutEffect(() => {
		if (!view.ask) return;
		setTab("desktop");
		setListed(false);
		let live = true;
		void refetch().then((r) => {
			if (live && r.isSuccess) setListed(true);
		});
		return () => {
			live = false;
		};
	}, [view.ask, refetch]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 提示与换页的写法每次渲染都是新的，只看数据
	useLayoutEffect(() => {
		if (!view.ask) return;
		const over = listed && still === false;
		if (!asking && !over) return;
		if (!asking) ended();
		onView({ ...view, ask: false });
	}, [view.ask, asking, listed, still]);
	const refocus = useRef(false);
	const selectScreen = (id: string) =>
		onView({ ...view, screen: id === ownScreen ? null : id });
	const binding = computer?.binding
		? bindingChoice(computer.binding)
		: "shared";
	// 实时 orb 的状态更新（WS 推送）先于状态接口的轮询
	const state = orb?.state ?? computer?.state;
	const pending = action.isPending ? action.variables : undefined;
	// 手机上放大是桌面自己的全屏页，只有桌面有
	const { big } = view;
	const phone = compact || isPhone();
	const page = big && !phone;
	const setBig = (next: boolean) => {
		if (next && phone) setTab("desktop");
		// 在点击里请求：进全屏需要用户手势
		if (next && isPhone()) void turnTo("landscape");
		onView({ ...view, big: next });
	};
	const onBack = useCallback(
		() => onView(big ? { ...view, big: false } : null),
		[onView, view, big],
	);
	const reset = async () => {
		// 独立电脑重置后马上新建一台；共享电脑下次用到时重建，用它的 Bot 都受影响
		const own = binding === "own";
		if (
			await confirmAction({
				title: own
					? t("assistantComputer.resetTitleOwn", { name })
					: t("assistantComputer.resetTitle"),
				body: own
					? t("assistantComputer.resetBodyOwn")
					: t("assistantComputer.resetBody"),
				action: t("assistantComputer.reset"),
				danger: true,
			})
		)
			action.mutate("reset");
	};
	// 可以唤醒：冻结、停机、失败；就绪时才能暂停
	const canWake =
		state === "frozen" || state === "stopped" || state === "failed";
	// 录的是这个 Bot 自己的屏；开始后切到桌面与这块屏
	const demo = useDemoRecorder({
		botId,
		botName: name,
		orb,
		screen: ownScreen,
		onStarted: () => {
			setTab("desktop");
			selectScreen(ownScreen);
		},
	});

	const settings = (
		<Link
			to={botSettingsPath(botId)}
			className="mt-1 inline-flex items-center gap-1 text-accent-ink text-sm hover:underline"
		>
			<Icon name="settings" size={14} aria-hidden />
			{t("assistantComputer.openSettings")}
		</Link>
	);
	let body: ReactNode;
	if (!computer)
		body = status.error ? (
			<div className="px-3 pt-1">
				<LoadError query={status} />
			</div>
		) : (
			<div
				data-testid="computer-loading"
				className="flex flex-col gap-2.5 px-3"
			>
				<Skeleton variant="block" height={210} />
				<Skeleton variant="block" height={36} />
				<Skeleton variant="block" height={36} />
			</div>
		);
	else if (binding === "none")
		body = (
			<div data-testid="computer-unused" className="pt-[12vh]">
				<EmptyState icon="laptop" title={t("assistantComputer.unusedTitle")}>
					{settings}
				</EmptyState>
			</div>
		);
	else if (!orbId && binding === "own")
		body = (
			<div data-testid="computer-gone" className="pt-[12vh]">
				<EmptyState icon="laptop" title={t("assistantComputer.goneTitle")}>
					{settings}
				</EmptyState>
			</div>
		);
	else if (!orbId)
		body = (
			<div data-testid="computer-empty" className="pt-[12vh]">
				<EmptyState icon="laptop" title={t("assistantComputer.noneTitle")}>
					<Button
						variant="accent"
						icon="play"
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
				botId={botId}
				orbId={orbId}
				computer={computer}
				orb={orb}
				state={state}
				big={page}
			/>
		);
	else
		body = (
			<div
				role="tabpanel"
				aria-label={t(`assistantComputer.tabs.${tab}`)}
				className="h-full"
			>
				{tab === "files" ? (
					<FilesTab
						orbId={orbId}
						state={state}
						canWake={canWake}
						waking={pending !== undefined}
						onWake={() => action.mutate("wake")}
					/>
				) : orb ? (
					<OrbDesktop
						orb={orb}
						screen={screen}
						onWake={() => action.mutateAsync("wake")}
						onAnswerAsk={(ask, value) =>
							answerUi(ask.threadId, {
								type: "extension_ui_response",
								id: ask.requestId,
								value,
							})
						}
						onBack={big && phone ? () => setBig(false) : undefined}
						rail={{
							computer: true,
							title: name,
							fill: big,
							onBig: setBig,
							screens: screens && (
								<ScreenSwitcher
									orb={orb}
									screens={screens}
									value={screen}
									own={ownScreen}
									onChange={selectScreen}
									refocus={refocus}
								/>
							),
						}}
					/>
				) : orbList.error ? (
					<div className="px-3 pt-1">
						<LoadError query={orbList} />
					</div>
				) : (
					<div className="grid h-40 place-items-center">
						<Spinner />
					</div>
				)}
			</div>
		);

	const title =
		botId === PRIMARY_BOT_ID
			? t("assistantComputer.title")
			: t("assistantComputer.botTitle", { name });
	const stateLine = orbId && (
		<span
			data-testid="computer-state"
			className="flex min-w-0 items-center gap-1.5 text-muted text-xs leading-4"
		>
			{state && <OrbBead state={state} size={10} />}
			<span className="truncate">{state ? t(`orbState.${state}`) : "—"}</span>
			{pending && <Spinner size={11} />}
		</span>
	);
	const tabs = orbId && (
		<div
			role="tablist"
			onKeyDown={focusKeys}
			aria-label={title}
			className={`flex gap-0.5 rounded-full bg-inset p-0.5 ${page ? "shrink-0" : "mx-3 mb-2.5 shrink-0"}`}
		>
			{TABS.map((k) => (
				<button
					key={k}
					type="button"
					role="tab"
					aria-selected={tab === k}
					data-tab={k}
					onClick={() => setTab(k)}
					className={`${tabClass(tab === k)} flex-1 justify-center ${tab === k ? "bg-[var(--segment-on)] shadow-xs" : ""}`}
				>
					<Icon name={TAB_ICON[k]} size={13} aria-hidden />
					{t(`assistantComputer.tabs.${k}`)}
				</button>
			))}
		</div>
	);
	const menuItems: MenuItem[] = [
		{
			key: "copy",
			icon: "copy",
			label: t("assistantComputer.copyId"),
			native: { copy: orbId ?? "" },
			onSelect: async () => {
				const ok = await copyToClipboard(orbId ?? "");
				showToast(
					ok
						? { text: t("common.copied") }
						: { text: t("contextMenu.copyFailed"), tone: "err" },
				);
			},
		},
		{
			key: "settings",
			icon: "settings",
			label: t("assistantComputer.openSettings"),
			onSelect: () => navigate(botSettingsPath(botId)),
		},
		{
			key: "reset",
			icon: "rotateCcw",
			danger: true,
			disabled: pending !== undefined,
			label: t("assistantComputer.reset"),
			onSelect: () => void reset(),
		},
	];
	const power =
		state === "ready"
			? ({ key: "pause", icon: "pause", off: false } as const)
			: ({ key: "wake", icon: "play", off: !canWake } as const);
	const powerLabel = t(`assistantComputer.${power.key}`);
	const press = () => action.mutate(power.key);
	const sizeLabel = big
		? t("assistantComputer.shrink")
		: t("assistantComputer.enlarge");

	return (
		<RailLayer
			testId="computer-layer"
			back={back}
			onBack={onBack}
			big={page}
			heading={
				page ? (
					<div className="flex min-w-0 flex-1 items-center gap-2">
						<div className="flex min-w-0 flex-1 items-center gap-2">
							<Icon
								name="laptop"
								size={16}
								className="shrink-0 text-faint"
								aria-hidden
							/>
							<h2 className="min-w-0 truncate font-semibold text-sm">
								{title}
							</h2>
							{stateLine}
						</div>
						{tabs}
						<span className="flex-1" />
					</div>
				) : (
					<div className="min-w-0 flex-1">
						<h2 className="truncate font-semibold text-sm leading-[18px]">
							{title}
						</h2>
						{stateLine}
					</div>
				)
			}
			actions={
				<div
					data-testid="computer-status"
					className="flex shrink-0 items-center gap-0.5"
				>
					{orbId && (
						<>
							<DemoControl rec={demo} compact={!page} />
							{page ? (
								<Button
									size="sm"
									variant={power.key === "wake" ? "accent" : undefined}
									icon={power.icon}
									className="mx-1"
									pending={pending !== undefined}
									disabled={power.off}
									onClick={press}
								>
									{powerLabel}
								</Button>
							) : (
								<IconButton
									icon={power.icon}
									label={powerLabel}
									pending={pending !== undefined}
									disabled={power.off}
									onClick={press}
								/>
							)}
						</>
					)}
					{(orbId || big) && (
						<IconButton
							data-testid="computer-size"
							icon={big ? "minimize" : "maximize"}
							label={sizeLabel}
							onClick={() => setBig(!big)}
						/>
					)}
					{orbId && (
						<Menu
							items={menuItems}
							sheet={() => ({
								title,
								sub: stateLine,
								picture: (
									<AssistantAvatar botId={botId} size={40} shape="circle" />
								),
								tiles: ["copy", "settings"],
							})}
							trigger={(p) => (
								<IconButton
									{...p}
									icon="more"
									label={t("assistantComputer.more")}
								/>
							)}
						/>
					)}
				</div>
			}
			bar={
				<>
					{!page && tabs}
					{computer && status.error ? (
						<div className="shrink-0 px-3 pb-2.5">
							<LoadError query={status} />
						</div>
					) : null}
					{orbId && action.error ? (
						<div className="shrink-0 px-3 pb-2.5">
							<ErrorText error={action.error} />
						</div>
					) : null}
					{orbId && <DemoResultBar rec={demo} botName={name} />}
				</>
			}
		>
			{body}
		</RailLayer>
	);
}
