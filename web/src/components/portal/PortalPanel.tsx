/**
 * Portal 标签（计划 M4 5.2）：顶部一条（后退、服务与路径、谁能打开、在新窗口打开、更多），下方 iframe 显示 orb 上受管服务的 portal。
 * 窄的时候后退收进「更多」，「谁能打开」只剩图标；字号放大后更窄时地址栏里的刷新也只留在「更多」。
 *
 * 导航模型：面板维护一个「工具条历史」栈（初始 = 所选 portal 首个链接的路径），从服务菜单选择或在地址栏里回车时入栈；
 * 后退 / 前进在栈内移动，刷新 = 以同一地址重建 iframe。iframe 内部的跳转跨源读不到，不进这个栈。
 * iframe 先到 portal 主机的 `/__oryn/login?next=<路径>`（所有者直接回跳，否则走主域名授权握手）。
 * 服务没在跑时不加载 iframe，直接给启动或重启；orb 冻结时不管服务状态：iframe 的请求自己会唤醒 orb 并显示过渡页。
 */
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useBoxOfOrb } from "../../api/box-queries";
import type { Orb, Schemas } from "../../api/client";
import { useServiceAction } from "../../api/queries";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { isImeKeyEvent } from "../../lib/ime";
import { useThread } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { BoxStartLink } from "../boxes/BoxStartLink";
import { useWidthAtLeast } from "../files/hooks";
import { SERVICE_TONE, ServiceLogDialog } from "../thread/ServicesSection";
import { StartFailed } from "../thread/StartFailed";
import { useOrbOf } from "../thread/ThreadHeader";
import { StatusDot } from "../ui/data";
import { Icon } from "../ui/icons";
import {
	Button,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
} from "../ui/primitives";
import { AccessPopover } from "./AccessPopover";
import {
	firstLinkPath,
	normalizePath,
	portalFrameSrc,
	portalHost,
	portalUrl,
} from "./portal-url";

type OrbPortal = Schemas["OrbPortal"];
type OrbService = Schemas["OrbService"];

/** 工具条放得下文字按钮和后退的宽度 */
const WIDE = 420;

/** 这些状态下网页一定打不开，不加载 iframe。`unhealthy` 只是探测没过，网页可能是好的，照常加载。 */
type Down = "stopped" | "failed" | "wait";
const DOWN: Partial<Record<OrbService["status"], Down>> = {
	stopped: "stopped",
	failed: "failed",
	starting: "wait",
	backoff: "wait",
};

/**
 * 被嵌页面的沙箱：不含 `allow-top-navigation`（不能把 Oryn 整页带走）；`allow-same-origin` 是安全的，
 * 因为 portal 主机与主站不同源。
 */
export const PORTAL_SANDBOX =
	"allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-modals allow-downloads";

/** 工具条历史里的一站：端口 + 路径。 */
interface Stop {
	port: number;
	path: string;
}

interface History {
	stops: Stop[];
	index: number;
}

/** 从 portal 的首个链接开始的新历史。 */
function startAt(portal: OrbPortal): History & { first: Stop } {
	const first = { port: portal.port, path: firstLinkPath(portal) };
	return { stops: [first], index: 0, first };
}

/** 地址栏前面的菜单：全部 portal 的链接，按 `folder` 分组成子菜单；多个端口时提示端口号。 */
function linkItems(
	portals: readonly OrbPortal[],
	at: Stop,
	go: (stop: Stop) => void,
): MenuItem[] {
	const many = portals.length > 1;
	const top: MenuItem[] = [];
	const folders = new Map<string, MenuItem[]>();
	for (const p of portals)
		p.links.forEach((link, i) => {
			const item: MenuItem = {
				key: `${p.port}:${i}`,
				label: link.title,
				checked: p.port === at.port && normalizePath(link.path) === at.path,
				hint: many ? `:${p.port}` : normalizePath(link.path),
				onSelect: () => go({ port: p.port, path: normalizePath(link.path) }),
			};
			if (!link.folder) top.push(item);
			else
				folders.set(link.folder, [...(folders.get(link.folder) ?? []), item]);
		});
	return [
		...top,
		...[...folders].map(([folder, children]) => ({
			key: `folder:${folder}`,
			label: folder,
			icon: "folder" as const,
			children,
		})),
	];
}

function PortalView({
	threadId,
	orb,
	template,
	portals,
	portal,
}: {
	threadId: string;
	orb: Orb;
	template: string;
	portals: readonly OrbPortal[];
	portal: OrbPortal;
}): ReactNode {
	const { t } = useTranslation();
	const rootRef = useRef<HTMLDivElement>(null);
	const wide = useWidthAtLeast(rootRef, WIDE);
	const [logOf, setLogOf] = useState<string | null>(null);
	const [hist, setHist] = useState<History>(() => startAt(portal));
	// 每次导航 / 刷新递增，用作 iframe 的 key（同一地址也重新加载）
	const [nonce, setNonce] = useState(0);
	// 胶囊里正在编辑的路径；null = 显示当前路径
	const [draft, setDraft] = useState<string | null>(null);

	let stop = hist.stops[hist.index];
	// 端口被外部改了（信息面板的「打开」、所选 portal 消失）：历史从该 portal 的首个链接重新开始
	if (!stop || stop.port !== portal.port) {
		const fresh = startAt(portal);
		setHist(fresh);
		stop = fresh.first;
	}

	const moveTo = (next: History) => {
		const target = next.stops[next.index];
		if (!target) return;
		setHist(next);
		setNonce((n) => n + 1);
		setDraft(null);
		if (target.port !== portal.port)
			uiStore.getState().setPortalPort(threadId, target.port);
	};
	const go = (target: Stop) =>
		moveTo({
			stops: [...hist.stops.slice(0, hist.index + 1), target],
			index: hist.index + 1,
		});

	const host = portalHost(template, stop.port);
	const linkTitle =
		portal.links.find((l) => normalizePath(l.path) === stop.path)?.title ??
		portal.service;
	const url = portalUrl(template, stop.port, stop.path);
	const links = linkItems(portals, stop, go);
	const service = orb.services?.find((s) => s.name === portal.service);
	// orb 不在运行时服务状态不作数：照常加载，请求自己会唤醒它（没启动起来的、停着的 box 叫不醒，给原因和按钮）
	const live = orb.state === "ready" ? service : undefined;
	const down = live && DOWN[live.status];
	const boxOff = orb.box === true && orb.state === "stopped";
	const box = useBoxOfOrb(boxOff ? orb.id : undefined);

	const reload = () => setNonce((n) => n + 1);
	const back: MenuItem = {
		key: "back",
		icon: "back",
		label: t("portal.back"),
		disabled: hist.index === 0,
		onSelect: () => moveTo({ ...hist, index: hist.index - 1 }),
	};
	const more: MenuItem[] = [
		{
			key: "copy",
			icon: "copy",
			label: t("portal.copyUrl"),
			onSelect: () => void copyWithToast(url),
		},
		...(wide
			? []
			: [
					{
						key: "reload",
						icon: "refresh" as const,
						label: t("portal.reload"),
						onSelect: reload,
					},
					back,
				]),
		{
			key: "forward",
			icon: "forward",
			label: t("portal.forward"),
			disabled: hist.index >= hist.stops.length - 1,
			onSelect: () => moveTo({ ...hist, index: hist.index + 1 }),
		},
	];
	if (service)
		more.push({
			key: "log",
			icon: "terminal",
			label: t("portal.log"),
			disabled: orb.state !== "ready",
			onSelect: () => setLogOf(service.name),
		});

	const chip = (
		<>
			<StatusDot tone={live ? SERVICE_TONE[live.status] : "neutral"} />
			<span className="max-w-24 truncate font-medium text-fg">
				{portal.service}
			</span>
			<span className="@max-[20rem]:hidden shrink-0 text-faint tabular-nums">
				:{stop.port}
			</span>
		</>
	);
	const chipTitle = `${host}${live ? ` · ${t(`services.status.${live.status}`)}` : ""}`;

	return (
		<div
			ref={rootRef}
			className="@container flex h-full min-h-0 flex-col"
			data-testid="portal-panel"
		>
			<div
				role="toolbar"
				aria-label={t("portal.toolbar")}
				// 菜单和弹层压在别人的网页上，底色不能透：深色下网页多半是白的，透过来字就看不清
				className="flex shrink-0 items-center gap-1 border-border border-b px-2.5 py-2 [--glass:var(--panel)]"
			>
				{wide && (
					<IconButton
						icon="back"
						box="sm"
						label={t("portal.back")}
						disabled={hist.index === 0}
						onClick={back.onSelect}
					/>
				)}
				<form
					className="flex h-8 min-w-0 flex-1 items-center gap-1.5 rounded-md border border-border bg-raised px-1 text-xs transition-[border-color,box-shadow] duration-150 has-[input:focus]:border-accent has-[input:focus]:ring-3 has-[input:focus]:ring-accent/20 pointer-coarse:h-10"
					onSubmit={(e) => {
						e.preventDefault();
						if (draft !== null)
							go({ port: stop.port, path: normalizePath(draft) });
					}}
				>
					{links.length > 1 ? (
						<Menu
							align="left"
							items={links}
							trigger={(p) => (
								<button
									type="button"
									data-testid="portal-service"
									aria-label={t("portal.links", { name: portal.service })}
									title={chipTitle}
									className="inline-flex h-6 shrink-0 items-center gap-1.5 rounded-sm bg-fg/6 px-2 transition-colors hover:bg-fg/10 pointer-coarse:h-8"
									{...p}
								>
									{chip}
									<Icon
										name="chevronDown"
										size={10}
										className="shrink-0"
										aria-hidden
									/>
								</button>
							)}
						/>
					) : (
						<span
							data-testid="portal-service"
							title={chipTitle}
							className="inline-flex h-6 shrink-0 items-center gap-1.5 px-1.5"
						>
							{chip}
						</span>
					)}
					<input
						aria-label={t("portal.path")}
						spellCheck={false}
						autoCapitalize="off"
						autoCorrect="off"
						className="h-full min-w-8 flex-1 bg-transparent text-[13px] text-fg outline-none focus-visible:outline-none pointer-coarse:text-base"
						value={draft ?? stop.path}
						onChange={(e) => setDraft(e.target.value)}
						onBlur={() => setDraft(null)}
						onKeyDown={(e) => {
							if (e.key === "Escape" && !isImeKeyEvent(e.nativeEvent)) {
								setDraft(null);
								e.currentTarget.blur();
							}
						}}
					/>
					<IconButton
						type="button"
						icon="refresh"
						box="xs"
						label={t("portal.reload")}
						className="@max-[20rem]:hidden"
						onClick={reload}
					/>
				</form>
				<AccessPopover orbId={orb.id} portal={portal} iconOnly={!wide} />
				<Button
					variant="soft"
					size="sm"
					title={t("portal.openNew")}
					className="shrink-0 pointer-coarse:h-10"
					disabled={orb.state === "failed" || boxOff}
					onClick={() =>
						window.open(
							portalFrameSrc(template, stop.port, stop.path),
							"_blank",
							"noopener",
						)
					}
				>
					{t("portal.open")}
				</Button>
				<Menu
					items={more}
					trigger={(p) => (
						<IconButton icon="more" box="sm" label={t("portal.more")} {...p} />
					)}
				/>
			</div>
			<div className="min-h-0 flex-1 overflow-hidden">
				{orb.state === "failed" ? (
					<div className="h-full overflow-y-auto p-2.5">
						<StartFailed threadId={threadId} orb={orb} />
					</div>
				) : boxOff ? (
					<EmptyState
						icon="globe"
						title={t("boxes.off")}
						action={<BoxStartLink box={box} />}
					/>
				) : live && down ? (
					<ServiceDown
						orbId={orb.id}
						service={live}
						kind={down}
						onLog={() => setLogOf(live.name)}
					/>
				) : (
					<iframe
						key={nonce}
						data-testid="portal-frame"
						title={t("portal.frameTitle", { title: linkTitle })}
						src={portalFrameSrc(template, stop.port, stop.path)}
						sandbox={PORTAL_SANDBOX}
						allow="clipboard-write; fullscreen"
						referrerPolicy="no-referrer"
						className="block h-full w-full border-0 bg-inset"
					/>
				)}
			</div>
			{logOf !== null && (
				<ServiceLogDialog
					orbId={orb.id}
					name={logOf}
					onClose={() => setLogOf(null)}
				/>
			)}
		</div>
	);
}

/** 服务没在跑：说明情况，给一个动作。正在起来的只等，起来后自动换成网页。 */
function ServiceDown({
	orbId,
	service,
	kind,
	onLog,
}: {
	orbId: string;
	service: OrbService;
	kind: Down;
	onLog: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const action = useServiceAction(orbId);
	const { name, exitCode, error } = service;
	const why =
		kind !== "failed"
			? null
			: error
				? t(`services.errors.${error as "port_conflict"}`, {
						defaultValue: error,
					})
				: exitCode !== undefined
					? t("terminal.exitCode", { code: exitCode })
					: null;
	return (
		<div
			data-testid="portal-down"
			data-status={service.status}
			className="flex h-full flex-col items-center justify-center"
		>
			{kind === "wait" ? (
				<p className="m-0 flex items-center gap-2 text-muted text-sm">
					<Spinner />
					{t(
						service.status === "backoff"
							? "portal.restarting"
							: "portal.starting",
						{ name },
					)}
				</p>
			) : (
				<EmptyState
					icon={kind === "failed" ? "alert" : "globe"}
					tone={kind === "failed" ? "err" : "neutral"}
					title={t(kind === "failed" ? "portal.failed" : "portal.stopped", {
						name,
					})}
					action={
						<div className="flex items-center gap-2">
							<Button
								variant="accent"
								icon={kind === "failed" ? "restart" : "play"}
								busy={action.isPending}
								onClick={() =>
									action.mutate({
										name,
										action: kind === "failed" ? "restart" : "start",
									})
								}
							>
								{t(kind === "failed" ? "panel.restart" : "portal.start")}
							</Button>
							{kind === "failed" && (
								<Button variant="soft" onClick={onLog}>
									{t("env.log")}
								</Button>
							)}
						</div>
					}
				>
					{why}
				</EmptyState>
			)}
			<ErrorText error={action.error} />
		</div>
	);
}

export default function PortalPanel({
	threadId,
}: {
	threadId: string;
	orbId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const template = useThread(threadId, (s) => s.thread?.portalUrlTemplate);
	const chosen = useUi((s) => s.portalPort[threadId]);
	if (!orb || orb.state === "deleted")
		return (
			<EmptyState icon="box" title={t("portal.orbGone")}>
				{t("portal.orbGoneHint")}
			</EmptyState>
		);
	if (!template)
		return (
			<EmptyState icon="globe" title={t("portal.disabledTitle")}>
				{t("portal.disabledHint")}
			</EmptyState>
		);
	const portals = orb.portals ?? [];
	const portal = portals.find((p) => p.port === chosen) ?? portals[0];
	if (!portal) return <EmptyState icon="globe" title={t("portal.none")} />;
	return (
		// 换线程即重建：工具条历史属于线程
		<PortalView
			key={threadId}
			threadId={threadId}
			orb={orb}
			template={template}
			portals={portals}
			portal={portal}
		/>
	);
}
